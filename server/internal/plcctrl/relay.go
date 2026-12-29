package plcctrl

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"plc-sim-platform/bridge/pkg/driver"
	"plc-sim-platform/server/internal/model"
)

type relayEnvelope struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// RelayController 把 PLC 读写请求透明转发给学生机运行的 plc-bridge.exe（/api/bridge-ws）。
// 不含任何物理模型逻辑，仅完成 I/O 透传。
type RelayController struct {
	mu              sync.RWMutex
	writeMu         sync.Mutex
	conn            *websocket.Conn
	pending         map[string]chan relayEnvelope
	seq             atomic.Int64
	cfg             model.ControllerConfig
	profile         model.IOProfile
	feedbackMode    string
	feedbackEnabled bool
	plcConnected    bool
	rttMs           int64
	lastErr         string
	tags            map[string]any
	forced          map[string]bool
	activeTags      map[string]bool
	lastInputs      map[string]any
}

func NewRelay(profile model.IOProfile) *RelayController {
	return &RelayController{
		pending:         map[string]chan relayEnvelope{},
		profile:         profile,
		feedbackMode:    defaultFeedbackMode(profile.FeedbackMode),
		feedbackEnabled: true,
		tags:            map[string]any{},
		forced:          map[string]bool{},
		lastInputs:      map[string]any{},
	}
}

func (rc *RelayController) Mode() string { return "bridge-relay" }

// AttachBridge 将反向接入的透明 plc-bridge.exe WebSocket 挂载到当前控制器。
func (rc *RelayController) AttachBridge(conn *websocket.Conn) {
	rc.mu.Lock()
	if rc.conn != nil {
		_ = rc.conn.Close()
	}
	rc.conn = conn
	rc.lastErr = ""
	rc.mu.Unlock()

	go func() {
		defer func() {
			rc.mu.Lock()
			if rc.conn == conn {
				rc.conn = nil
				rc.plcConnected = false
			}
			for id, ch := range rc.pending {
				close(ch)
				delete(rc.pending, id)
			}
			rc.mu.Unlock()
		}()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var env relayEnvelope
			if err := json.Unmarshal(data, &env); err != nil {
				continue
			}
			rc.mu.Lock()
			ch, ok := rc.pending[env.ID]
			if ok {
				delete(rc.pending, env.ID)
			}
			rc.mu.Unlock()
			if ok {
				ch <- env
			}
		}
	}()
}

func (rc *RelayController) call(ctx context.Context, typ string, payload any) (relayEnvelope, error) {
	rc.mu.RLock()
	conn := rc.conn
	rc.mu.RUnlock()
	if conn == nil {
		return relayEnvelope{}, fmt.Errorf("学生机透明桥接 plc-bridge.exe 尚未接入当前会话")
	}
	id := fmt.Sprintf("r-%d", rc.seq.Add(1))
	b, _ := json.Marshal(payload)
	ch := make(chan relayEnvelope, 1)
	rc.mu.Lock()
	rc.pending[id] = ch
	rc.mu.Unlock()

	raw, _ := json.Marshal(relayEnvelope{ID: id, Type: typ, Payload: b})
	rc.writeMu.Lock()
	err := conn.WriteMessage(websocket.TextMessage, raw)
	rc.writeMu.Unlock()
	if err != nil {
		rc.mu.Lock()
		delete(rc.pending, id)
		rc.mu.Unlock()
		return relayEnvelope{}, err
	}

	select {
	case <-ctx.Done():
		rc.mu.Lock()
		delete(rc.pending, id)
		rc.mu.Unlock()
		return relayEnvelope{}, ctx.Err()
	case env, ok := <-ch:
		if !ok {
			return relayEnvelope{}, fmt.Errorf("桥接连接已断开")
		}
		if env.Type == "error" {
			return env, fmt.Errorf("%s", env.Error)
		}
		return env, nil
	case <-time.After(2 * time.Second):
		rc.mu.Lock()
		delete(rc.pending, id)
		rc.mu.Unlock()
		return relayEnvelope{}, fmt.Errorf("等待桥接响应超时")
	}
}

func (rc *RelayController) Connect(ctx context.Context, cfg model.ControllerConfig, profile model.IOProfile) error {
	proto := cfg.Protocol
	if proto == "" {
		proto = profile.DefaultProtocol
	}
	if proto == "" {
		proto = "slmp3e"
	}
	rc.mu.Lock()
	rc.cfg = cfg
	rc.cfg.Protocol = proto
	rc.profile = profile
	if cfg.FeedbackMode != "" {
		rc.feedbackMode = defaultFeedbackMode(cfg.FeedbackMode)
	}
	if cfg.FeedbackEnabled != nil {
		rc.feedbackEnabled = *cfg.FeedbackEnabled
	}
	rc.mu.Unlock()

	env, err := rc.call(ctx, "connect", driver.Config{
		Protocol: proto, Host: cfg.Host, Port: cfg.Port, UnitID: cfg.UnitID, TimeoutMs: cfg.TimeoutMs,
	})
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if err != nil {
		rc.plcConnected = false
		rc.lastErr = err.Error()
		return err
	}
	var res struct {
		RTTMs int64 `json:"rttMs"`
	}
	_ = json.Unmarshal(env.Payload, &res)
	rc.plcConnected = true
	rc.rttMs = res.RTTMs
	rc.lastErr = ""
	return nil
}

func (rc *RelayController) Close() error {
	rc.mu.RLock()
	conn := rc.conn
	rc.mu.RUnlock()
	if conn != nil {
		_, _ = rc.call(context.Background(), "disconnect", map[string]any{})
	}
	rc.mu.Lock()
	rc.plcConnected = false
	rc.mu.Unlock()
	return nil
}

func (rc *RelayController) ReadOutputs(ctx context.Context) (map[string]any, error) {
	rc.mu.RLock()
	prof := rc.profile
	fm := rc.feedbackMode
	connected := rc.plcConnected
	rc.mu.RUnlock()
	if !connected {
		return rc.copyTags(), fmt.Errorf("bridge-relay 尚未连接现场 PLC")
	}
	specs := make([]driver.TagSpec, 0, len(prof.Tags))
	for _, tm := range prof.Tags {
		if tm.Dir != "out" {
			continue
		}
		if rc.activeTags != nil && !rc.activeTags[tm.ID] {
			continue
		}
		eff := tm.EffectiveAddr(fm)
		if eff == "" && !(rc.cfg.Protocol == "modbus-tcp" && tm.ModbusAddr != "") {
			continue
		}
		specs = append(specs, driver.TagSpec{ID: tm.ID, Addr: eff, ModbusAddr: tm.ModbusAddr, Type: tm.Type})
	}
	if len(specs) == 0 {
		return rc.copyTags(), nil
	}
	env, err := rc.call(ctx, "batch_read", map[string]any{"tags": specs})
	if err != nil {
		rc.mu.Lock()
		rc.lastErr = err.Error()
		rc.mu.Unlock()
		return rc.copyTags(), err
	}
	var res struct {
		Values map[string]any `json:"values"`
		RTTMs  int64          `json:"rttMs"`
	}
	_ = json.Unmarshal(env.Payload, &res)
	rc.mu.Lock()
	rc.rttMs = res.RTTMs
	for k, v := range res.Values {
		if !rc.forced[k] {
			rc.tags[k] = v
		}
	}
	out := rc.copyTagsLocked()
	rc.mu.Unlock()
	return out, nil
}

func (rc *RelayController) WriteInputs(ctx context.Context, inputs map[string]any) error {
	rc.mu.Lock()
	for k, v := range inputs {
		rc.tags[k] = v
	}
	enabled := rc.feedbackEnabled && rc.plcConnected
	prof := rc.profile
	fm := rc.feedbackMode
	rc.mu.Unlock()
	if !enabled {
		return nil
	}
	writes := make([]driver.WriteOp, 0)
	for _, tm := range prof.Tags {
		if tm.Dir != "in" {
			continue
		}
		if rc.activeTags != nil && !rc.activeTags[tm.ID] {
			continue
		}
		eff := tm.EffectiveAddr(fm)
		if eff == "" && !(rc.cfg.Protocol == "modbus-tcp" && tm.ModbusAddr != "") {
			continue
		}
		v, ok := inputs[tm.ID]
		if !ok {
			continue
		}
		rc.mu.RLock()
		prev, hasPrev := rc.lastInputs[tm.ID]
		rc.mu.RUnlock()
		if hasPrev && fmt.Sprint(prev) == fmt.Sprint(v) {
			continue
		}
		writes = append(writes, driver.WriteOp{ID: tm.ID, Addr: eff, ModbusAddr: tm.ModbusAddr, Type: tm.Type, Value: v})
	}
	if len(writes) == 0 {
		return nil
	}
	if _, err := rc.call(ctx, "write", map[string]any{"writes": writes}); err != nil {
		return err
	}
	rc.mu.Lock()
	for _, w := range writes {
		rc.lastInputs[w.ID] = w.Value
	}
	rc.mu.Unlock()
	return nil
}

func (rc *RelayController) WriteOutput(tagID string, val any) error {
	rc.mu.Lock()
	rc.tags[tagID] = val
	prof := rc.profile
	fm := rc.feedbackMode
	rc.mu.Unlock()
	for _, tm := range prof.Tags {
		if tm.ID == tagID {
			eff := tm.EffectiveAddr(fm)
			if eff == "" && !(rc.cfg.Protocol == "modbus-tcp" && tm.ModbusAddr != "") {
				return nil
			}
			_, err := rc.call(context.Background(), "write", map[string]any{
				"writes": []driver.WriteOp{{ID: tm.ID, Addr: eff, ModbusAddr: tm.ModbusAddr, Type: tm.Type, Value: val}},
			})
			return err
		}
	}
	return nil
}

func (rc *RelayController) ForceTag(tagID string, val any, locked bool) error {
	rc.mu.Lock()
	if locked {
		rc.forced[tagID] = true
		rc.tags[tagID] = val
	} else {
		delete(rc.forced, tagID)
	}
	rc.mu.Unlock()
	if locked {
		return rc.WriteOutput(tagID, val)
	}
	return nil
}

func (rc *RelayController) SetPreset(preset string) error {
	_ = preset
	return fmt.Errorf("真机透传模式下请使用真实 PLC 程序运行逻辑")
}

func (rc *RelayController) ApplyProfile(profile model.IOProfile, feedbackMode string) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.profile = profile
	if feedbackMode != "" {
		rc.feedbackMode = defaultFeedbackMode(feedbackMode)
	}
	rc.lastInputs = map[string]any{}
}

func (rc *RelayController) SetActiveTags(active map[string]bool) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.activeTags = active
}

func (rc *RelayController) SetFeedbackEnabled(enabled bool) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.feedbackEnabled = enabled
	rc.lastInputs = map[string]any{}
}

func (rc *RelayController) Status() model.ControllerStatus {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return model.ControllerStatus{
		Mode:            "bridge-relay",
		Protocol:        rc.cfg.Protocol,
		Connected:       rc.plcConnected,
		BridgeOnline:    rc.conn != nil,
		Host:            rc.cfg.Host,
		Port:            rc.cfg.Port,
		RTTMs:           rc.rttMs,
		FeedbackEnabled: rc.feedbackEnabled,
		FeedbackMode:    rc.feedbackMode,
		ProfileID:       rc.profile.ID,
		ErrorHint:       rc.lastErr,
	}
}

func (rc *RelayController) SnapshotTags() (map[string]any, map[string]bool) {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	cp := rc.copyTagsLocked()
	fc := make(map[string]bool, len(rc.forced))
	for k, v := range rc.forced {
		fc[k] = v
	}
	return cp, fc
}

func (rc *RelayController) BuildRegisters(profile model.IOProfile, plant model.PlantState) []model.RegisterEntry {
	_ = plant
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return buildRegistersFromProfile(profile, rc.feedbackMode, rc.tags, rc.forced)
}

func (rc *RelayController) copyTags() map[string]any {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return rc.copyTagsLocked()
}

func (rc *RelayController) copyTagsLocked() map[string]any {
	out := make(map[string]any, len(rc.tags))
	for k, v := range rc.tags {
		out[k] = v
	}
	return out
}
