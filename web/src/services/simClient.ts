import { ref, shallowRef } from 'vue';
import type { SensorBindingPatch, StateSnapshot, TagAddrPatch } from '../types';
import { loadSensorOverrides, loadTagOverrides } from './localConfig';
import { getSessionId } from './session';

/**
 * 全站唯一实时通信客户端（连接 /api/sim-ws?session=<id>）。
 * 前端不判断虚拟或真机，0 条 isVirtual 分支逻辑。
 */
export const sessionId = ref(getSessionId());
export const wsConnected = ref(false);
export const snapshot = shallowRef<StateSnapshot | null>(null);
export const lastError = ref('');
export const historyMap = ref<Record<string, Array<{ ts: number; v: number }>>>({});

let ws: WebSocket | null = null;
let reconnectTimer: number | null = null;
let started = false;
const MAX_POINTS = 180;

function recordHistory(snap: StateSnapshot) {
  const map = historyMap.value;
  const ts = snap.ts;
  // 记录 6 大核心关键曲线 + 传感器曲线
  const push = (key: string, v: number) => {
    let arr = map[key];
    if (!arr) {
      arr = [];
      map[key] = arr;
    }
    arr.push({ ts, v });
    if (arr.length > MAX_POINTS) arr.shift();
  };
  push('__tank_level', snap.plant.tank.levelPct);
  push('__tank_sp', snap.plant.tank.setpoint);
  push('__heat_temp', snap.plant.heat.tempC);
  push('__heat_sp', snap.plant.heat.setpointC);
  for (const s of snap.sensors) {
    if (s.kind === 'analog' && typeof s.value === 'number') {
      push(s.id, s.value);
    } else if (s.kind === 'bool') {
      push(s.id, s.value ? 1 : 0);
    }
  }
}

export function startSimClient() {
  if (started) return;
  started = true;
  connect();
}

function connect() {
  if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) return;
  const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
  const url = `${proto}//${location.host}/api/sim-ws?session=${encodeURIComponent(sessionId.value)}`;
  ws = new WebSocket(url);

  ws.onopen = () => {
    wsConnected.value = true;
    lastError.value = '';
    // 建连即把浏览器 localStorage 中保存的点位与模型覆盖同步至本隔离会话
    syncAllOverrides();
  };

  ws.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data);
      if (msg.type === 'snapshot' && msg.payload) {
        snapshot.value = msg.payload as StateSnapshot;
        recordHistory(snapshot.value);
      } else if (msg.type === 'error' && msg.message) {
        lastError.value = msg.message;
      }
    } catch {
      // ignore malformed
    }
  };

  ws.onclose = () => {
    wsConnected.value = false;
    ws = null;
    if (reconnectTimer !== null) clearTimeout(reconnectTimer);
    reconnectTimer = window.setTimeout(connect, 1800);
  };

  ws.onerror = () => {
    wsConnected.value = false;
  };
}

export function sendCmd(type: string, payload: Record<string, unknown> = {}) {
  lastError.value = '';
  if (!ws || ws.readyState !== WebSocket.OPEN) {
    lastError.value = '与仿真服务尚未连接，请稍候重试';
    return;
  }
  ws.send(JSON.stringify({ type, payload }));
}

export function writeOutput(tagId: string, value: unknown) {
  sendCmd('write_output', { tagId, value });
}

export function forceTag(tagId: string, value: unknown, locked: boolean) {
  sendCmd('force_tag', { tagId, value, locked });
}

export function plantAction(action: string, payload: Record<string, unknown> = {}) {
  sendCmd('plant_action', { action, ...payload });
}

export function setPreset(preset: string) {
  sendCmd('set_preset', { preset });
}

export function switchController(cfg: Record<string, unknown>) {
  sendCmd('switch_controller', cfg);
}

export function setFeedback(enabled: boolean, feedbackMode: string) {
  sendCmd('set_feedback', { enabled, feedbackMode });
}

export function setModuleEnabled(module: string, enabled: boolean) {
  sendCmd('set_module_enabled', { module, enabled });
}

export function updateTagMappings(profileId: string, overrides: Record<string, TagAddrPatch>) {
  sendCmd('update_tag_mappings', { profileId, overrides });
}

export function updateSensorBinding(id: string, patch: SensorBindingPatch) {
  sendCmd('update_sensor_binding', { id, ...patch });
}

export function syncAllOverrides(profileId = '') {
  if (!ws || ws.readyState !== WebSocket.OPEN) return;
  ws.send(
    JSON.stringify({
      type: 'sync_overrides',
      payload: {
        profileId: profileId || snapshot.value?.profile.id || 'mitsubishi_fx5u',
        tagOverrides: loadTagOverrides(),
        sensorOverrides: loadSensorOverrides(),
      },
    }),
  );
}

export function clearError() {
  lastError.value = '';
}
