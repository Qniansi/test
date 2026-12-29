import * as THREE from 'three';
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js';
import { DRACOLoader } from 'three/examples/jsm/loaders/DRACOLoader.js';

export interface ScreenHandle {
  name: string;
  mesh: THREE.Mesh;
  canvas: HTMLCanvasElement;
  ctx: CanvasRenderingContext2D;
  tex: THREE.CanvasTexture;
  lastText: string;
}

export interface BoundAsset {
  root: THREE.Group;
  nodes: Map<string, THREE.Object3D>;
  lamps: Map<string, THREE.MeshStandardMaterial>;
  screens: Map<string, ScreenHandle>;
  basePos: Map<string, THREE.Vector3>;
  baseScale: Map<string, THREE.Vector3>;
  baseRot: Map<string, THREE.Euler>;
  weights: Map<string, THREE.Object3D>;
  interactiveMeshes: THREE.Object3D[];
}

let sharedLoader: GLTFLoader | null = null;
const glbCache = new Map<string, Promise<THREE.Group>>();

function getLoader(): GLTFLoader {
  if (sharedLoader) return sharedLoader;
  const loader = new GLTFLoader();
  const draco = new DRACOLoader();
  draco.setDecoderPath('/draco/');
  loader.setDRACOLoader(draco);
  sharedLoader = loader;
  return loader;
}

function createScreenCanvas(mesh: THREE.Mesh, name: string): ScreenHandle {
  const canvas = document.createElement('canvas');
  canvas.width = 256;
  canvas.height = 128;
  const ctx = canvas.getContext('2d')!;
  const tex = new THREE.CanvasTexture(canvas);
  tex.colorSpace = THREE.SRGBColorSpace;
  tex.flipY = false; // glTF UV 原点在左上

  const mat = new THREE.MeshStandardMaterial({
    map: tex,
    emissiveMap: tex,
    emissive: new THREE.Color(0xffffff),
    emissiveIntensity: 0.9,
    roughness: 0.18,
    metalness: 0.05,
  });
  mesh.material = mat;
  return { name, mesh, canvas, ctx, tex, lastText: '' };
}

export function drawScreen(
  handle: ScreenHandle | undefined,
  text: string,
  opts?: { sub?: string; fg?: string; bg?: string },
) {
  if (!handle) return;
  const key = `${text}|${opts?.sub ?? ''}|${opts?.fg ?? ''}|${opts?.bg ?? ''}`;
  if (handle.lastText === key) return;
  handle.lastText = key;

  const { ctx, canvas, tex } = handle;
  ctx.fillStyle = opts?.bg ?? '#0c1622';
  ctx.fillRect(0, 0, canvas.width, canvas.height);

  ctx.fillStyle = opts?.fg ?? '#38f59a';
  ctx.textAlign = 'center';
  ctx.textBaseline = 'middle';
  const mainY = opts?.sub ? canvas.height * 0.44 : canvas.height * 0.52;
  ctx.font = 'bold 54px Consolas, monospace';
  ctx.fillText(text, canvas.width / 2, mainY);

  if (opts?.sub) {
    ctx.fillStyle = '#94a3b8';
    ctx.font = 'bold 22px Consolas, sans-serif';
    ctx.fillText(opts.sub, canvas.width / 2, canvas.height * 0.79);
  }
  tex.needsUpdate = true;
}

export function setLamp(asset: BoundAsset | null, name: string, on: boolean, colorHex?: number, onIntensity = 2.0) {
  if (!asset) return;
  const mat = asset.lamps.get(name);
  if (!mat) return;
  if (colorHex !== undefined) {
    mat.emissive.setHex(colorHex);
  }
  mat.emissiveIntensity = on ? onIntensity : 0.06;
}

/**
 * 加载 /models/<fileName>（缓存克隆，独立材质实例），并绑定全部已验收节点前缀。
 * 若缺失文件则回退为轻量占位白模，确保任何情况下页面不白屏。
 */
export async function loadBoundGlb(fileName: string, opts?: { fallbackSize?: [number, number, number]; createScreens?: boolean }): Promise<BoundAsset> {
  let rawPromise = glbCache.get(fileName);
  if (!rawPromise) {
    rawPromise = getLoader()
      .loadAsync(`/models/${fileName}`)
      .then((g) => g.scene);
    glbCache.set(fileName, rawPromise);
  }

  let root: THREE.Group;
  try {
    const src = await rawPromise;
    root = src.clone(true);
  } catch {
    root = new THREE.Group();
    const [w, h, d] = opts?.fallbackSize ?? [0.12, 0.12, 0.12];
    const box = new THREE.Mesh(
      new THREE.BoxGeometry(w, h, d),
      new THREE.MeshStandardMaterial({ color: 0xcbd5e1, roughness: 0.6 }),
    );
    box.position.y = h / 2;
    root.add(box);
  }

  return bindAsset(root, opts?.createScreens ?? true);
}

export function bindAsset(root: THREE.Group, createScreens = true): BoundAsset {
  const asset: BoundAsset = {
    root,
    nodes: new Map(),
    lamps: new Map(),
    screens: new Map(),
    basePos: new Map(),
    baseScale: new Map(),
    baseRot: new Map(),
    weights: new Map(),
    interactiveMeshes: [],
  };

  root.traverse((obj) => {
    if (obj instanceof THREE.Mesh) {
      obj.castShadow = true;
      obj.receiveShadow = true;
      if (obj.material instanceof THREE.MeshStandardMaterial) {
        if (obj.material.transparent && obj.material.opacity < 0.5) {
          obj.castShadow = false;
          obj.material = obj.material.clone();
          obj.material.depthWrite = false;
        }
      }
    }

    const name = obj.name || '';
    if (!name) return;
    if (!asset.nodes.has(name)) {
      asset.nodes.set(name, obj);
      asset.basePos.set(name, obj.position.clone());
      asset.baseScale.set(name, obj.scale.clone());
      asset.baseRot.set(name, obj.rotation.clone());
    }

    if (name.startsWith('weight_')) {
      asset.weights.set(name, obj);
    }

    if (obj instanceof THREE.Mesh) {
      if (name.startsWith('lamp_') || name === 'heater_core' || name === 'heater_tip' || name === 'beam_laser') {
        if (obj.material instanceof THREE.MeshStandardMaterial) {
          const cloned = obj.material.clone();
          obj.material = cloned;
          asset.lamps.set(name, cloned);
        }
      } else if (createScreens && name.startsWith('screen_')) {
        asset.screens.set(name, createScreenCanvas(obj, name));
      } else if (name.startsWith('btn_') || name.startsWith('sw_')) {
        asset.interactiveMeshes.push(obj);
      }
    }
  });

  return asset;
}

export function setWireframe(root: THREE.Object3D, wire: boolean) {
  root.traverse((obj) => {
    if (obj instanceof THREE.Mesh) {
      const mats = Array.isArray(obj.material) ? obj.material : [obj.material];
      for (const m of mats) {
        if (m instanceof THREE.MeshStandardMaterial) {
          m.wireframe = wire;
        }
      }
    }
  });
}

export function frameObject(camera: THREE.PerspectiveCamera, target: THREE.Vector3, obj: THREE.Object3D, pad = 1.45) {
  const box = new THREE.Box3().setFromObject(obj);
  const size = new THREE.Vector3();
  const center = new THREE.Vector3();
  box.getSize(size);
  box.getCenter(center);
  const maxDim = Math.max(size.x, size.y, size.z, 0.05);
  const fov = (camera.fov * Math.PI) / 180;
  const dist = (maxDim / 2 / Math.tan(fov / 2)) * pad;
  target.copy(center);
  camera.position.set(center.x + dist * 0.45, center.y + dist * 0.35, center.z + dist * 0.95);
  camera.near = Math.max(0.01, dist / 200);
  camera.far = Math.max(25, dist * 15);
  camera.updateProjectionMatrix();
}
