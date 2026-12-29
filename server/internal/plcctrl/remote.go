package plcctrl

import (
	"context"
	"fmt"
	"sync"
	"time"

	"plc-sim-platform/bridge/pkg/driver"
	"plc-sim-platform/server/internal/model"
)

// RemoteController 直接通过共享 PLCDriver（SLMP 3E / Modbus TCP / 未来的 S7）连接真实 PLC。
// 遵循与 VirtualController 完全一致的语义点位读写契约。
type RemoteController struct {
	mu              sync.RWMutex
	mode            string
	drv             driver.PLCDriver
	cfg             model.ControllerConfig
	profile         model.IOProfile
	feedbackMode    string
	feedbackEnabled bool
	connected       bool
	rttMs           int64
	lastErr         string
	tags            map[string]any
	forced          map[string]bool
	activeTags      map[string]bool
	lastInputs      map[string]any
}

func NewRemote(mode string, profile model.IOProfile) *RemoteController {
	return &RemoteController{
		mode:            mode,
		profile:         profile,
		feedbackMode:    defaultFeedbackMode(profile.FeedbackMode),
		feedbackEnabled: true,
		tags:            map[string]any{},
		forced:          map[string]bool{},
		lastInputs:      map[string]any{},
	}
}

func (r *RemoteController) Mode() string { return r.mode }

func (r *RemoteController) Connect(ctx context.Context, cfg model.ControllerConfig, profile model.IOProfile) error {
	drv, err := driver.NewDriver(r.mode)
	if err != nil {
		return err
	}
	start := time.Now()
	dcfg := driver.Config{
		Protocol:  r.mode,
		Host:      cfg.Host,
		Port:      cfg.Port,
		UnitID:    cfg.UnitID,
		TimeoutMs: cfg.TimeoutMs,
	}
	if err := drv.Connect(ctx, dcfg); err != nil {
		r.mu.Lock()
		r.connected = false
		r.lastErr = err.Error()
		r.mu.Unlock()
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.drv != nil {
		_ = r.drv.Close()
	}
	r.drv = drv
	r.cfg = cfg
	r.profile = profile
	if cfg.FeedbackMode != "" {
		r.feedbackMode = defaultFeedbackMode(cfg.FeedbackMode)
	}
	if cfg.FeedbackEnabled != nil {
		r.feedbackEnabled = *cfg.FeedbackEnabled
	}
	r.connected = true
	r.rttMs = time.Since(start).Milliseconds()
	r.lastErr = ""
	return nil
}

func (r *RemoteController) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connected = false
	if r.drv != nil {
		err := r.drv.Close()
		r.drv = nil
		return err
	}
	return nil
}

func (r *RemoteController) ReadOutputs(ctx context.Context) (map[string]any, error) {
	r.mu.RLock()
	drv := r.drv
	prof := r.profile
	fm := r.feedbackMode
	r.mu.RUnlock()

	if drv == nil {
		return r.copyTags(), fmt.Errorf("真机控制器未连接")
	}

	specs := make([]driver.TagSpec, 0, len(prof.Tags))
	for _, tm := range prof.Tags {
		if tm.Dir != "out" {
			continue
		}
		if r.activeTags != nil && !r.activeTags[tm.ID] {
			continue
		}
		eff := tm.EffectiveAddr(fm)
		if eff == "" && !(r.mode == "modbus-tcp" && tm.ModbusAddr != "") {
			continue
		}
		specs = append(specs, driver.TagSpec{
			ID:         tm.ID,
			Addr:       eff,
			ModbusAddr: tm.ModbusAddr,
			Type:       tm.Type,
		})
	}
	if len(specs) == 0 {
		return r.copyTags(), nil
	}
	start := time.Now()
	vals, err := drv.BatchRead(ctx, specs)
	r.mu.Lock()
	r.rttMs = time.Since(start).Milliseconds()
	if err != nil {
		r.lastErr = err.Error()
		r.connected = false
		out := r.copyTagsLocked()
		r.mu.Unlock()
		return out, err
	}
	r.lastErr = ""
	r.connected = true
	for k, v := range vals {
		if !r.forced[k] {
			r.tags[k] = v
		}
	}
	out := r.copyTagsLocked()
	r.mu.Unlock()
	return out, nil
}

func (r *RemoteController) WriteInputs(ctx context.Context, inputs map[string]any) error {
	r.mu.RLock()
	drv := r.drv
	prof := r.profile
	fm := r.feedbackMode
	enabled := r.feedbackEnabled
	r.mu.RUnlock()

	r.mu.Lock()
	for k, v := range inputs {
		r.tags[k] = v
	}
	r.mu.Unlock()

	if !enabled || drv == nil {
		return nil
	}
	writes := make([]driver.WriteOp, 0, len(prof.Tags))
	for _, tm := range prof.Tags {
		if tm.Dir != "in" {
			continue
		}
		if r.activeTags != nil && !r.activeTags[tm.ID] {
			continue
		}
		eff := tm.EffectiveAddr(fm)
		if eff == "" && !(r.mode == "modbus-tcp" && tm.ModbusAddr != "") {
			continue
		}
		v, ok := inputs[tm.ID]
		if !ok {
			continue
		}
		r.mu.RLock()
		prev, hasPrev := r.lastInputs[tm.ID]
		r.mu.RUnlock()
		if hasPrev && fmt.Sprint(prev) == fmt.Sprint(v) {
			continue // 增量回写，降低真机总线负载
		}
		writes = append(writes, driver.WriteOp{
			ID:         tm.ID,
			Addr:       eff,
			ModbusAddr: tm.ModbusAddr,
			Type:       tm.Type,
			Value:      v,
		})
	}
	if len(writes) == 0 {
		return nil
	}
	if err := drv.BatchWrite(ctx, writes); err != nil {
		r.mu.Lock()
		r.lastErr = err.Error()
		r.mu.Unlock()
		return err
	}
	r.mu.Lock()
	for _, w := range writes {
		r.lastInputs[w.ID] = w.Value
	}
	r.mu.Unlock()
	return nil
}

func (r *RemoteController) WriteOutput(tagID string, val any) error {
	r.mu.Lock()
	r.tags[tagID] = val
	drv := r.drv
	prof := r.profile
	fm := r.feedbackMode
	r.mu.Unlock()
	if drv == nil {
		return fmt.Errorf("真机控制器未连接")
	}
	for _, tm := range prof.Tags {
		if tm.ID == tagID {
			eff := tm.EffectiveAddr(fm)
			if eff == "" && !(r.mode == "modbus-tcp" && tm.ModbusAddr != "") {
				return nil // 未绑定地址的点位仅更新会话内存
			}
			return drv.BatchWrite(context.Background(), []driver.WriteOp{{
				ID: tm.ID, Addr: eff, ModbusAddr: tm.ModbusAddr, Type: tm.Type, Value: val,
			}})
		}
	}
	return nil
}

func (r *RemoteController) ForceTag(tagID string, val any, locked bool) error {
	r.mu.Lock()
	if locked {
		r.forced[tagID] = true
		r.tags[tagID] = val
	} else {
		delete(r.forced, tagID)
	}
	r.mu.Unlock()
	if locked {
		return r.WriteOutput(tagID, val)
	}
	return nil
}

func (r *RemoteController) SetPreset(preset string) error {
	_ = preset
	return fmt.Errorf("真机模式下请通过 PLC 自身程序运行逻辑（预设逻辑包仅在虚拟 PLC 模式下生效）")
}

func (r *RemoteController) ApplyProfile(profile model.IOProfile, feedbackMode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.profile = profile
	if feedbackMode != "" {
		r.feedbackMode = defaultFeedbackMode(feedbackMode)
	}
	r.lastInputs = map[string]any{}
}

func (r *RemoteController) SetActiveTags(active map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.activeTags = active
}

func (r *RemoteController) SetFeedbackEnabled(enabled bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.feedbackEnabled = enabled
	r.lastInputs = map[string]any{}
}

func (r *RemoteController) Status() model.ControllerStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return model.ControllerStatus{
		Mode:            r.mode,
		Protocol:        r.mode,
		Connected:       r.connected,
		BridgeOnline:    true,
		Host:            r.cfg.Host,
		Port:            r.cfg.Port,
		RTTMs:           r.rttMs,
		FeedbackEnabled: r.feedbackEnabled,
		FeedbackMode:    r.feedbackMode,
		ProfileID:       r.profile.ID,
		ErrorHint:       r.lastErr,
	}
}

func (r *RemoteController) SnapshotTags() (map[string]any, map[string]bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cp := r.copyTagsLocked()
	fc := make(map[string]bool, len(r.forced))
	for k, v := range r.forced {
		fc[k] = v
	}
	return cp, fc
}

func (r *RemoteController) BuildRegisters(profile model.IOProfile, plant model.PlantState) []model.RegisterEntry {
	_ = plant
	r.mu.RLock()
	defer r.mu.RUnlock()
	return buildRegistersFromProfile(profile, r.feedbackMode, r.tags, r.forced)
}

func (r *RemoteController) copyTags() map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.copyTagsLocked()
}

func (r *RemoteController) copyTagsLocked() map[string]any {
	out := make(map[string]any, len(r.tags))
	for k, v := range r.tags {
		out[k] = v
	}
	return out
}
