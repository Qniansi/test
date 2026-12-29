import * as THREE from 'three';
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js';
import type { SensorDef, StateSnapshot } from '../../types';
import { setupBrightLabEnv } from '../brightLabEnv';
import { BoundAsset, drawScreen, frameObject, loadBoundGlb, setLamp, setWireframe } from '../glbLoader';

export type ModuleSceneKind = 'plc' | 'servo' | 'vfd' | 'liquid' | 'weighing' | 'heating';

/**
 * 统一的独立 3D 模块仿真视口控制器（直接驱动已验收精模 GLB）。
 */
export class ModuleViewport {
  private container: HTMLElement;
  private renderer: THREE.WebGLRenderer;
  private scene: THREE.Scene;
  private camera: THREE.PerspectiveCamera;
  private controls: OrbitControls;
  private disposeEnv: () => void;
  private rootGroup = new THREE.Group();
  private assets = new Map<string, BoundAsset>();
  private kind: ModuleSceneKind;
  private raf = 0;
  private disposed = false;
  private raycaster = new THREE.Raycaster();
  private pointer = new THREE.Vector2();
  private onInteract?: (tagName: string) => void;
  private downPos = { x: 0, y: 0 };

  constructor(container: HTMLElement, kind: ModuleSceneKind, onInteract?: (tagName: string) => void) {
    this.container = container;
    this.kind = kind;
    this.onInteract = onInteract;

    this.scene = new THREE.Scene();
    this.renderer = new THREE.WebGLRenderer({ antialias: true });
    this.renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
    this.renderer.setSize(container.clientWidth, container.clientHeight);
    container.appendChild(this.renderer.domElement);

    this.camera = new THREE.PerspectiveCamera(
      36,
      Math.max(1, container.clientWidth) / Math.max(1, container.clientHeight),
      0.01,
      20,
    );
    this.controls = new OrbitControls(this.camera, this.renderer.domElement);
    this.controls.enableDamping = true;
    this.controls.maxPolarAngle = Math.PI * 0.495;

    this.disposeEnv = setupBrightLabEnv(this.scene, this.renderer, { floorSize: 4, gridDiv: 20 });
    this.scene.add(this.rootGroup);

    window.addEventListener('resize', this.handleResize);
    this.renderer.domElement.addEventListener('pointerdown', this.handleDown);
    this.renderer.domElement.addEventListener('pointerup', this.handleUp);
    this.animate();
  }

  async load() {
    switch (this.kind) {
      case 'plc': {
        const plc = await loadBoundGlb('plc_fx5u.glb', { createScreens: false });
        plc.root.position.set(-0.025, 0.08, 0);
        const aio = await loadBoundGlb('plc_aio_module.glb', { createScreens: false });
        aio.root.position.set(0.075, 0.08, 0);
        // 简约导轨底座
        const rail = new THREE.Mesh(
          new THREE.BoxGeometry(0.32, 0.035, 0.008),
          new THREE.MeshStandardMaterial({ color: 0x9aa6b4, metalness: 0.75, roughness: 0.35 }),
        );
        rail.position.set(0.01, 0.08, -0.004);
        this.rootGroup.add(rail, plc.root, aio.root);
        this.assets.set('plc', plc);
        break;
      }
      case 'servo': {
        const stage = await loadBoundGlb('servo_stage_module.glb', { createScreens: false });
        stage.root.position.set(-0.06, 0, 0.05);
        const motor = await loadBoundGlb('servo_motor.glb', { createScreens: false });
        // servo_motor.glb 原点在输出轴中心，与滑台联轴器 y=44mm 同轴对接
        motor.root.position.set(0.2095, 0.044, 0.05);
        motor.root.rotation.set(0, Math.PI, 0);
        const d1 = await loadBoundGlb('servo_drive.glb', { createScreens: true });
        d1.root.position.set(-0.12, 0.14, -0.18);
        const d2 = await loadBoundGlb('servo_drive.glb', { createScreens: true });
        d2.root.position.set(-0.06, 0.14, -0.18);
        this.rootGroup.add(stage.root, motor.root, d1.root, d2.root);
        this.assets.set('stage', stage);
        this.assets.set('motor', motor);
        this.assets.set('d1', d1);
        this.assets.set('d2', d2);
        break;
      }
      case 'vfd': {
        const vfd = await loadBoundGlb('vfd_unit.glb', { createScreens: true });
        vfd.root.position.set(-0.15, 0.11, -0.04);
        const motor = await loadBoundGlb('ac_motor_3ph.glb', { createScreens: false });
        motor.root.position.set(0.11, 0, 0.02);
        this.rootGroup.add(vfd.root, motor.root);
        this.assets.set('vfd', vfd);
        this.assets.set('motor', motor);
        break;
      }
      case 'liquid': {
        const tank = await loadBoundGlb('liquid_level_module.glb', { createScreens: false });
        this.rootGroup.add(tank.root);
        this.assets.set('tank', tank);
        break;
      }
      case 'weighing': {
        const w = await loadBoundGlb('weighing_module.glb', { createScreens: true });
        const ws = await loadBoundGlb('weigh_test_weights.glb', { createScreens: false });
        ws.root.position.set(-0.03, 0.0904, -0.0425);
        this.rootGroup.add(w.root, ws.root);
        this.assets.set('weigh', w);
        this.assets.set('weights', ws);
        break;
      }
      case 'heating': {
        const h = await loadBoundGlb('heating_ssr_module.glb', { createScreens: true });
        h.root.position.set(-0.04, 0, 0);
        const ssr = await loadBoundGlb('ssr_relay.glb', { createScreens: false });
        ssr.root.position.set(0.19, 0.075, -0.04);
        this.rootGroup.add(h.root, ssr.root);
        this.assets.set('heat', h);
        this.assets.set('ssr', ssr);
        break;
      }
    }
    this.resetView();
  }

  resetView() {
    frameObject(this.camera, this.controls.target, this.rootGroup, this.kind === 'servo' ? 1.5 : 1.65);
    this.controls.update();
  }

  setWire(wire: boolean) {
    setWireframe(this.rootGroup, wire);
  }

  updateSnapshot(snap: StateSnapshot) {
    const p = snap.plant;
    switch (this.kind) {
      case 'plc': {
        const plc = this.assets.get('plc') ?? null;
        setLamp(plc, 'lamp_pwr', p.lampPwr, 0x00ff66, 2.0);
        setLamp(plc, 'lamp_run', !p.estop, 0x00ff66, 2.0);
        setLamp(plc, 'lamp_err', p.alarms.length > 0, 0xff2222, 2.2);
        for (let i = 0; i < 16; i++) {
          const xReg = snap.registers.find((r) => r.group === 'X' && r.addr === `X${i.toString(8)}`);
          const yReg = snap.registers.find((r) => r.group === 'Y' && r.addr === `Y${i.toString(8)}`);
          setLamp(plc, `lamp_di${i}`, Boolean(xReg?.value), 0x22e866, 2.1);
          setLamp(plc, `lamp_do${i}`, Boolean(yReg?.value), 0xff8800, 2.1);
        }
        break;
      }
      case 'servo': {
        const stage = this.assets.get('stage') ?? null;
        const motor = this.assets.get('motor') ?? null;
        const d1 = this.assets.get('d1') ?? null;
        const d2 = this.assets.get('d2') ?? null;
        if (stage) {
          const sl = stage.nodes.get('slider_stage');
          const base = stage.basePos.get('slider_stage');
          if (sl && base) sl.position.x = base.x + (p.servo.posMm - 200) / 1000;
          const sc = stage.nodes.get('rotor_screw');
          if (sc) sc.rotation.x = p.servo.motorAngle;
          setLamp(stage, 'lamp_lim_l', p.servo.limitLeft, 0xff4400, 2.3);
          setLamp(stage, 'lamp_lim_r', p.servo.limitRight, 0xff4400, 2.3);
        }
        if (motor) {
          const rt = motor.nodes.get('rotor_servo');
          if (rt) rt.rotation.x = p.servo.motorAngle;
        }
        if (d1) {
          setLamp(d1, 'lamp_pwr', true, 0x00ee66, 1.9);
          setLamp(d1, 'lamp_alm', p.servo.alarmCode !== 0, 0xff2222, 2.2);
          drawScreen(d1.screens.get('screen_status'), p.servo.alarmCode ? `AL.${p.servo.alarmCode}` : `${p.servo.posMm.toFixed(1)}`, {
            sub: p.servo.alarmCode ? 'ALARM' : 'mm POS',
            fg: p.servo.alarmCode ? '#ff5555' : '#38f59a',
          });
        }
        if (d2) {
          setLamp(d2, 'lamp_pwr', true, 0x00ee66, 1.9);
          setLamp(d2, 'lamp_alm', p.servo.alarmCode !== 0, 0xff2222, 2.2);
          drawScreen(d2.screens.get('screen_status'), `${Math.round(p.servo.servo2Rpm)}`, {
            sub: 'rpm FOL',
            fg: '#60a5fa',
          });
        }
        break;
      }
      case 'vfd': {
        const vfd = this.assets.get('vfd') ?? null;
        const motor = this.assets.get('motor') ?? null;
        if (vfd) {
          setLamp(vfd, 'lamp_run', p.vfd.running, 0x00ff66, 2.2);
          setLamp(vfd, 'lamp_fwd', p.vfd.direction === 1, 0x00ff66, 2.2);
          setLamp(vfd, 'lamp_rev', p.vfd.direction === -1, 0xffaa00, 2.2);
          setLamp(vfd, 'lamp_alm', p.vfd.faultCode !== 0 || p.vfd.sto, 0xff2222, 2.3);
          drawScreen(vfd.screens.get('screen_freq'), `${p.vfd.freqFb.toFixed(1)}`, {
            sub: p.vfd.sto ? 'STO' : p.vfd.faultCode ? `E.${p.vfd.faultCode}` : 'Hz',
            fg: p.vfd.faultCode || p.vfd.sto ? '#ff5555' : '#38f59a',
          });
        }
        if (motor) {
          const rot = motor.nodes.get('rotor_motor');
          if (rot) rot.rotation.x = p.vfd.rotorRad;
        }
        break;
      }
      case 'liquid': {
        const tk = this.assets.get('tank') ?? null;
        if (!tk) break;
        const liq = tk.nodes.get('liquid_tank');
        const baseS = tk.baseScale.get('liquid_tank');
        if (liq && baseS) liq.scale.y = Math.max(0.01, (p.tank.levelPct / 100) * baseS.y);
        const pump = tk.nodes.get('rotor_pump');
        if (pump) pump.rotation.z = p.tank.pumpRad;
        const vIn = tk.nodes.get('valve_in');
        if (vIn) vIn.rotation.z = p.tank.valveIn ? 0 : Math.PI / 2;
        const vOut = tk.nodes.get('valve_out');
        if (vOut) vOut.rotation.z = p.tank.valveOut || p.tank.drainPct > 5 ? 0 : Math.PI / 2;
        setLamp(tk, 'lamp_pump', p.tank.pumpOn, 0x00ff66, 2.2);
        setLamp(tk, 'lamp_hi', p.tank.highSwitch, 0xff2222, 2.4);
        setLamp(tk, 'lamp_lo', p.tank.lowSwitch, 0xffaa00, 2.4);
        break;
      }
      case 'weighing': {
        const w = this.assets.get('weigh') ?? null;
        const ws = this.assets.get('weights') ?? null;
        if (w) {
          const tray = w.nodes.get('tray_weight');
          const bp = w.basePos.get('tray_weight');
          if (tray && bp) tray.position.y = bp.y - p.weigh.trayDipMm / 1000;
          setLamp(w, 'lamp_alm', p.weigh.overAlarm, 0xff2222, 2.4);
          drawScreen(w.screens.get('screen_weight'), `${Math.round(p.weigh.netG)}`, {
            sub: p.weigh.overAlarm ? 'OVER!' : `NET g`,
            fg: p.weigh.overAlarm ? '#ff5555' : '#38f59a',
          });
        }
        if (ws) {
          const active = new Set(p.weigh.weightsOn);
          ws.root.position.y = 0.0904 - p.weigh.trayDipMm / 1000;
          for (const k of ['500g', '1kg', '2kg']) {
            const obj = ws.weights.get(`weight_${k}`);
            if (obj) obj.visible = active.has(k);
          }
        }
        break;
      }
      case 'heating': {
        const h = this.assets.get('heat') ?? null;
        const ssr = this.assets.get('ssr') ?? null;
        if (h) {
          const ratio = Math.min(1, Math.max(0, (p.heat.tempC - 25) / 110));
          const hm = h.lamps.get('heater_core');
          if (hm) {
            hm.emissive.setRGB(ratio, ratio * 0.25, ratio * 0.04);
            hm.emissiveIntensity = p.heat.enabled ? 0.35 + ratio * 2.4 : ratio * 0.9;
          }
          setLamp(h, 'lamp_heat', p.heat.ssrOn, 0xff6600, 2.3);
          setLamp(h, 'lamp_ot', p.heat.overTemp, 0xff2222, 2.4);
          drawScreen(h.screens.get('screen_temp'), `${p.heat.tempC.toFixed(1)}`, {
            sub: p.heat.overTemp ? 'OVER!' : `SP ${p.heat.setpointC.toFixed(0)}°C`,
            fg: p.heat.overTemp ? '#ff5555' : '#ffb84d',
          });
        }
        if (ssr) setLamp(ssr, 'lamp_ssr', p.heat.ssrOn, 0xff5500, 2.4);
        break;
      }
    }
  }

  private handleDown = (ev: PointerEvent) => {
    this.downPos = { x: ev.clientX, y: ev.clientY };
  };

  private handleUp = (ev: PointerEvent) => {
    if (!this.onInteract) return;
    if (Math.hypot(ev.clientX - this.downPos.x, ev.clientY - this.downPos.y) > 5) return;
    const rect = this.renderer.domElement.getBoundingClientRect();
    this.pointer.x = ((ev.clientX - rect.left) / rect.width) * 2 - 1;
    this.pointer.y = -((ev.clientY - rect.top) / rect.height) * 2 + 1;
    this.raycaster.setFromCamera(this.pointer, this.camera);
    const hits = this.raycaster.intersectObject(this.rootGroup, true);
    if (hits.length && (hits[0].object.name.startsWith('btn_') || hits[0].object.name.startsWith('sw_'))) {
      this.onInteract(hits[0].object.name);
    }
  };

  private handleResize = () => {
    const w = Math.max(1, this.container.clientWidth);
    const h = Math.max(1, this.container.clientHeight);
    this.camera.aspect = w / h;
    this.camera.updateProjectionMatrix();
    this.renderer.setSize(w, h);
  };

  private animate = () => {
    if (this.disposed) return;
    this.raf = requestAnimationFrame(this.animate);
    this.controls.update();
    this.renderer.render(this.scene, this.camera);
  };

  dispose() {
    this.disposed = true;
    cancelAnimationFrame(this.raf);
    window.removeEventListener('resize', this.handleResize);
    this.renderer.domElement.removeEventListener('pointerdown', this.handleDown);
    this.renderer.domElement.removeEventListener('pointerup', this.handleUp);
    this.controls.dispose();
    this.disposeEnv();
    this.renderer.dispose();
    if (this.renderer.domElement.parentNode === this.container) {
      this.container.removeChild(this.renderer.domElement);
    }
  }
}

/**
 * 传感器 3D 单件检视 / 20 合 1 展台总览视口。
 */
export class Sensor3DViewport {
  private container: HTMLElement;
  private renderer: THREE.WebGLRenderer;
  private scene: THREE.Scene;
  private camera: THREE.PerspectiveCamera;
  private controls: OrbitControls;
  private disposeEnv: () => void;
  private asset: BoundAsset | null = null;
  private singleSensorId: string | null = null;
  private showcaseMode = false;
  private raf = 0;
  private disposed = false;

  constructor(container: HTMLElement, showcaseMode: boolean) {
    this.container = container;
    this.showcaseMode = showcaseMode;
    this.scene = new THREE.Scene();
    this.renderer = new THREE.WebGLRenderer({ antialias: true });
    this.renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
    this.renderer.setSize(container.clientWidth, container.clientHeight);
    container.appendChild(this.renderer.domElement);

    this.camera = new THREE.PerspectiveCamera(
      36,
      Math.max(1, container.clientWidth) / Math.max(1, container.clientHeight),
      0.005,
      20,
    );
    this.controls = new OrbitControls(this.camera, this.renderer.domElement);
    this.controls.enableDamping = true;
    this.controls.maxPolarAngle = Math.PI * 0.495;
    this.disposeEnv = setupBrightLabEnv(this.scene, this.renderer, { floorSize: 4, gridDiv: 20 });
    window.addEventListener('resize', this.handleResize);
    this.animate();
  }

  async loadModel(fileName: string, sensorId: string | null) {
    if (this.asset) this.scene.remove(this.asset.root);
    this.singleSensorId = sensorId;
    this.asset = await loadBoundGlb(fileName, { createScreens: true });
    this.scene.add(this.asset.root);
    frameObject(this.camera, this.controls.target, this.asset.root, this.showcaseMode ? 1.35 : 1.75);
    this.controls.update();
  }

  updateSensors(list: SensorDef[]) {
    if (!this.asset) return;
    if (!this.showcaseMode && this.singleSensorId) {
      const s = list.find((x) => x.id === this.singleSensorId);
      if (s) this.driveNode(this.asset, s);
    } else if (this.showcaseMode) {
      for (const s of list) {
        if (!s.showcaseNode) continue;
        const grp = this.asset.nodes.get(s.showcaseNode);
        if (!grp) continue;
        const valNum = typeof s.value === 'number' ? s.value : s.value ? 1 : 0;
        const norm = Math.max(0, Math.min(1, (valNum - s.params.min) / Math.max(0.001, s.params.max - s.params.min)));
        grp.traverse((ch) => {
          const nm = ch.name || '';
          if (nm.startsWith('rotor_')) ch.rotation.z = norm * Math.PI * 2;
          if (nm === 'lamp_alm' || nm === 'lamp_trig') {
            if (ch instanceof THREE.Mesh && ch.material instanceof THREE.MeshStandardMaterial) {
              ch.material.emissiveIntensity = s.alarm || (s.kind === 'bool' && Boolean(s.value)) ? 2.4 : 0.08;
            }
          }
          if (nm === 'lamp_pwr') {
            if (ch instanceof THREE.Mesh && ch.material instanceof THREE.MeshStandardMaterial) {
              ch.material.emissiveIntensity = s.enabled ? 1.8 : 0.05;
            }
          }
        });
      }
    }
  }

  private driveNode(a: BoundAsset, s: SensorDef) {
    const num = typeof s.value === 'number' ? s.value : s.value ? 1 : 0;
    const norm = Math.max(0, Math.min(1, (num - s.params.min) / Math.max(0.001, s.params.max - s.params.min)));
    setLamp(a, 'lamp_pwr', s.enabled, 0x00ff66, 2.0);
    setLamp(a, 'lamp_alm', s.alarm, 0xff2222, 2.4);
    setLamp(a, 'lamp_trig', s.kind === 'bool' ? Boolean(s.value) : s.alarm, 0xff8800, 2.3);
    setLamp(a, 'lamp_safe', s.kind === 'bool' ? !s.value : true, 0x00ff66, 2.0);
    setLamp(a, 'lamp_trip', s.kind === 'bool' ? Boolean(s.value) : false, 0xff2222, 2.3);
    setLamp(a, 'lamp_sense', Boolean(s.value), 0xff8800, 2.3);

    drawScreen(a.screens.get('screen_val'), s.kind === 'bool' ? (s.value ? 'ON' : 'OFF') : num.toFixed(1), {
      sub: s.unit || s.mode.toUpperCase(),
      fg: s.alarm ? '#ff5555' : '#38f59a',
    });
    for (const rn of ['rotor_angle', 'rotor_encoder', 'rotor_gear', 'rotor_shaft']) {
      const o = a.nodes.get(rn);
      if (o) o.rotation.z = norm * Math.PI * 2;
    }
    const sl = a.nodes.get('slider_rod');
    const bp = a.basePos.get('slider_rod');
    if (sl && bp) sl.position.x = bp.x + (norm - 0.5) * 0.08;
    const sf = a.nodes.get('slider_force');
    const sbp = a.basePos.get('slider_force');
    if (sf && sbp) sf.position.y = sbp.y - norm * 0.006;
    const ht = a.lamps.get('heater_tip');
    if (ht) {
      ht.emissive.setRGB(norm, norm * 0.25, 0);
      ht.emissiveIntensity = 0.2 + norm * 2.2;
    }
    const bm = a.lamps.get('beam_laser');
    if (bm) {
      bm.emissive.setHex(0xff2222);
      bm.emissiveIntensity = s.enabled ? 2.5 : 0.0;
    }
  }

  private handleResize = () => {
    const w = Math.max(1, this.container.clientWidth);
    const h = Math.max(1, this.container.clientHeight);
    this.camera.aspect = w / h;
    this.camera.updateProjectionMatrix();
    this.renderer.setSize(w, h);
  };

  private animate = () => {
    if (this.disposed) return;
    this.raf = requestAnimationFrame(this.animate);
    this.controls.update();
    this.renderer.render(this.scene, this.camera);
  };

  dispose() {
    this.disposed = true;
    cancelAnimationFrame(this.raf);
    window.removeEventListener('resize', this.handleResize);
    this.controls.dispose();
    this.disposeEnv();
    this.renderer.dispose();
    if (this.renderer.domElement.parentNode === this.container) {
      this.container.removeChild(this.renderer.domElement);
    }
  }
}
