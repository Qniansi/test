package plcctrl

import (
	"context"
	"fmt"
	"sync"

	"plc-sim-platform/bridge/pkg/address"
	"plc-sim-platform/server/internal/model"
)

// VirtualController 是内置虚拟三菱 FX5U 控制器（语义点位 + 7 套预设实训联动逻辑，不做自定义梯形图）。
type VirtualController struct {
	mu              sync.RWMutex
	profile         model.IOProfile
	feedbackMode    string
	feedbackEnabled bool
	preset          string
	tags            map[string]any
	forced          map[string]bool
	activeTags      map[string]bool // nil 表示不限制（单测兼容）；非 nil 由 SimSession 按需启停控制
	presetTick      int
	running         bool
}

func NewVirtual(profile model.IOProfile) *VirtualController {
	vc := &VirtualController{
		profile:         profile,
		feedbackMode:    defaultFeedbackMode(profile.FeedbackMode),
		feedbackEnabled: true,
		preset:          "idle",
		tags:            map[string]any{},
		forced:          map[string]bool{},
		running:         true,
	}
	vc.initDefaults()
	return vc
}

func (v *VirtualController) initDefaults() {
	v.tags = map[string]any{
		"do_lamp_pwr":        true,
		"do_lamp_run":        false,
		"do_lamp_warn":       false,
		"do_lamp_alm":        false,
		"do_buzzer":          false,
		"axis_cmd_enable":    true,
		"axis_cmd_home":      false,
		"axis_cmd_move":      false,
		"axis_cmd_jog_neg":   false,
		"axis_cmd_jog_pos":   false,
		"axis_cmd_reset":     false,
		"axis_target_mm":     200.0,
		"axis_speed_mms":     80.0,
		"axis_gear_ratio":    1.0,
		"axis_mode":          0,
		"vfd_cmd_fwd":        false,
		"vfd_cmd_rev":        false,
		"vfd_cmd_reset":      false,
		"vfd_ctrl_mode":      0,
		"vfd_freq_set":       25.0,
		"tank_pump_cmd":      false,
		"tank_valve_in_cmd":  false,
		"tank_valve_out_cmd": false,
		"tank_pid_auto":      false,
		"tank_sp_pct":        60.0,
		"tank_drain_pct":     0.0,
		"weigh_tare_cmd":     false,
		"weigh_thresh_g":     2500.0,
		"heat_cmd_on":        false,
		"heat_cmd_reset":     false,
		"heat_pid_auto":      true,
		"heat_sp_c":          65.0,
		"heat_max_c":         120.0,
		"heat_manual_duty":   50.0,
	}
	v.forced = map[string]bool{}
}

func (v *VirtualController) Mode() string { return "virtual" }

func (v *VirtualController) Connect(ctx context.Context, cfg model.ControllerConfig, profile model.IOProfile) error {
	_ = ctx
	v.mu.Lock()
	defer v.mu.Unlock()
	v.profile = profile
	if cfg.FeedbackMode != "" {
		v.feedbackMode = defaultFeedbackMode(cfg.FeedbackMode)
	} else {
		v.feedbackMode = defaultFeedbackMode(profile.FeedbackMode)
	}
	if cfg.FeedbackEnabled != nil {
		v.feedbackEnabled = *cfg.FeedbackEnabled
	}
	if cfg.Preset != "" {
		v.preset = cfg.Preset
	}
	v.running = true
	return nil
}

func (v *VirtualController) Close() error { return nil }

func (v *VirtualController) ReadOutputs(ctx context.Context) (map[string]any, error) {
	_ = ctx
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeTags == nil || v.activeTags["__mod_plc"] {
		v.runPresetLocked()
	}
	out := make(map[string]any, len(v.tags))
	for k, val := range v.tags {
		if v.activeTags == nil || v.activeTags[k] {
			out[k] = val
		}
	}
	return out, nil
}

func (v *VirtualController) WriteInputs(ctx context.Context, inputs map[string]any) error {
	_ = ctx
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.feedbackEnabled {
		return nil
	}
	for k, val := range inputs {
		if v.activeTags != nil && !v.activeTags[k] {
			continue
		}
		if v.forced[k] {
			continue
		}
		v.tags[k] = val
	}
	return nil
}

func (v *VirtualController) WriteOutput(tagID string, val any) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.tags[tagID] = val
	return nil
}

func (v *VirtualController) ForceTag(tagID string, val any, locked bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if locked {
		v.forced[tagID] = true
		v.tags[tagID] = val
	} else {
		delete(v.forced, tagID)
		if val != nil {
			v.tags[tagID] = val
		}
	}
	return nil
}

func (v *VirtualController) SetPreset(preset string) error {
	valid := map[string]bool{
		"idle": true, "plc_basic": true, "servo_pos": true,
		"vfd_speed": true, "tank_pid": true, "weigh_alarm": true, "heat_ctrl": true,
	}
	if !valid[preset] {
		return fmt.Errorf("未知预设逻辑包: %q", preset)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.preset = preset
	v.presetTick = 0
	// 应用该实训单元合理的默认输出状态
	switch preset {
	case "idle":
		v.tags["tank_pid_auto"] = false
		v.tags["heat_cmd_on"] = false
	case "plc_basic":
		v.tags["do_lamp_pwr"] = true
		v.tags["do_lamp_run"] = true
		v.tags["vfd_cmd_fwd"] = true
		v.tags["vfd_freq_set"] = 25.0
	case "servo_pos":
		v.tags["axis_cmd_enable"] = true
		v.tags["axis_speed_mms"] = 90.0
	case "vfd_speed":
		v.tags["vfd_cmd_fwd"] = true
		v.tags["vfd_cmd_rev"] = false
		v.tags["vfd_freq_set"] = 35.0
	case "tank_pid":
		v.tags["tank_pid_auto"] = true
		v.tags["tank_sp_pct"] = 65.0
	case "weigh_alarm":
		v.tags["weigh_thresh_g"] = 2000.0
	case "heat_ctrl":
		v.tags["heat_pid_auto"] = true
		v.tags["heat_sp_c"] = 70.0
		v.tags["heat_cmd_on"] = true
	}
	return nil
}

func (v *VirtualController) runPresetLocked() {
	v.presetTick++
	estop := boolOf(v.tags["di_estop"])
	trip := boolOf(v.tags["di_curtain_trip"])
	safe := !estop && !trip
	if !safe {
		v.tags["vfd_cmd_fwd"] = false
		v.tags["vfd_cmd_rev"] = false
		v.tags["tank_pump_cmd"] = false
		v.tags["heat_cmd_on"] = false
		v.tags["do_lamp_alm"] = true
		v.tags["do_lamp_run"] = false
		return
	}
	switch v.preset {
	case "plc_basic":
		// 自锁/互锁演示：按下启动置位运行，按下停止复位
		if boolOf(v.tags["di_start"]) {
			v.tags["do_lamp_run"] = true
			v.tags["vfd_cmd_fwd"] = true
		}
		if boolOf(v.tags["di_stop"]) {
			v.tags["do_lamp_run"] = false
			v.tags["vfd_cmd_fwd"] = false
			v.tags["vfd_cmd_rev"] = false
		}
	case "servo_pos":
		// 每 6 秒（120 ticks）在 60mm / 340mm 两点间往返演示
		if v.presetTick%120 == 1 {
			v.tags["axis_target_mm"] = 340.0
			v.tags["axis_cmd_move"] = true
		} else if v.presetTick%120 == 2 || v.presetTick%120 == 62 {
			v.tags["axis_cmd_move"] = false
		} else if v.presetTick%120 == 61 {
			v.tags["axis_target_mm"] = 60.0
			v.tags["axis_cmd_move"] = true
		}
	case "vfd_speed":
		// 20~50Hz 阶梯自动调节演示
		phase := (v.presetTick / 100) % 3
		if phase == 0 {
			v.tags["vfd_freq_set"] = 25.0
		} else if phase == 1 {
			v.tags["vfd_freq_set"] = 40.0
		} else {
			v.tags["vfd_freq_set"] = 50.0
		}
	case "tank_pid":
		v.tags["tank_pid_auto"] = true
	case "weigh_alarm":
		v.tags["do_lamp_alm"] = boolOf(v.tags["weigh_over_alm"])
		v.tags["do_buzzer"] = boolOf(v.tags["weigh_over_alm"])
	case "heat_ctrl":
		if !boolOf(v.tags["heat_ot_alm"]) {
			v.tags["heat_cmd_on"] = true
		}
	}
}

func (v *VirtualController) ApplyProfile(profile model.IOProfile, feedbackMode string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.profile = profile
	if feedbackMode != "" {
		v.feedbackMode = defaultFeedbackMode(feedbackMode)
	}
}

func (v *VirtualController) SetActiveTags(active map[string]bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.activeTags = active
}

func (v *VirtualController) SetFeedbackEnabled(enabled bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.feedbackEnabled = enabled
}

func (v *VirtualController) Status() model.ControllerStatus {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return model.ControllerStatus{
		Mode:            "virtual",
		Protocol:        "virtual-fx5u",
		Connected:       v.running,
		BridgeOnline:    true,
		RTTMs:           0,
		FeedbackEnabled: v.feedbackEnabled,
		FeedbackMode:    v.feedbackMode,
		ProfileID:       v.profile.ID,
		Preset:          v.preset,
	}
}

func (v *VirtualController) SnapshotTags() (map[string]any, map[string]bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	cp := make(map[string]any, len(v.tags))
	for k, val := range v.tags {
		cp[k] = val
	}
	fc := make(map[string]bool, len(v.forced))
	for k, val := range v.forced {
		fc[k] = val
	}
	return cp, fc
}

func (v *VirtualController) BuildRegisters(profile model.IOProfile, plant model.PlantState) []model.RegisterEntry {
	_ = plant
	v.mu.RLock()
	defer v.mu.RUnlock()
	return buildRegistersFromProfile(profile, v.feedbackMode, v.tags, v.forced)
}

func buildRegistersFromProfile(profile model.IOProfile, feedbackMode string, tags map[string]any, forced map[string]bool) []model.RegisterEntry {
	byAddr := map[string]model.TagMapping{}
	seenTag := map[string]bool{}
	for _, tm := range profile.Tags {
		eff := tm.EffectiveAddr(feedbackMode)
		if eff == "" {
			continue // 未绑定地址的点位不占寄存器表
		}
		if _, exists := byAddr[eff]; !exists {
			byAddr[eff] = tm
		}
	}
	entries := make([]model.RegisterEntry, 0, len(profile.Tags)+32)
	for _, grp := range profile.Groups {
		if grp.Prefix == "X" || grp.Prefix == "Y" || grp.Prefix == "I" || grp.Prefix == "Q" {
			for i := 0; i < grp.Count; i++ {
				addr := formatGroupAddr(grp, i)
				var tm model.TagMapping
				ok := false
				if t, hit := byAddr[addr]; hit {
					tm = t
					ok = true
				} else if grp.Prefix == "X" || grp.Prefix == "I" {
					// mapped 模式下也在 X/I 槽位展示已绑定点位的语义反馈对照
					for _, cand := range profile.Tags {
						if cand.EffectiveAddr(feedbackMode) == "" {
							continue
						}
						if cand.Dir == "in" && cand.Slot != nil && *cand.Slot == i {
							tm = cand
							ok = true
							break
						}
					}
				}
				entry := model.RegisterEntry{
					Addr:   addr,
					Group:  grp.Prefix,
					Type:   "bool",
					Dir:    grp.Dir,
					Value:  false,
					Forced: false,
				}
				if ok {
					entry.TagID = tm.ID
					entry.Label = tm.Label
					entry.Type = tm.Type
					entry.Value = tags[tm.ID]
					entry.Forced = forced[tm.ID]
					seenTag[tm.ID] = true
				}
				entries = append(entries, entry)
			}
			continue
		}
		matched := 0
		for _, tm := range profile.Tags {
			eff := tm.EffectiveAddr(feedbackMode)
			if eff == "" {
				continue
			}
			if len(eff) >= len(grp.Prefix) && eff[:len(grp.Prefix)] == grp.Prefix {
				matched++
				seenTag[tm.ID] = true
				entries = append(entries, model.RegisterEntry{
					Addr:   eff,
					Group:  grp.Prefix,
					TagID:  tm.ID,
					Label:  tm.Label,
					Type:   tm.Type,
					Dir:    tm.Dir,
					Value:  tags[tm.ID],
					Forced: forced[tm.ID],
				})
			}
		}
		if matched == 0 && (grp.Prefix == "T" || grp.Prefix == "C") {
			cnt := grp.Count
			if cnt > 8 {
				cnt = 8
			}
			for i := 0; i < cnt; i++ {
				entries = append(entries, model.RegisterEntry{
					Addr:  fmt.Sprintf("%s%d", grp.Prefix, i),
					Group: grp.Prefix,
					Label: "内部预留",
					Type:  "int",
					Dir:   grp.Dir,
					Value: 0,
				})
			}
		}
	}
	// 收录任何不在既有分组前缀内的自定义有效地址（例如 DB1.DBW0、LW0 或额外 X/Y 编号）
	for _, tm := range profile.Tags {
		eff := tm.EffectiveAddr(feedbackMode)
		if eff == "" || seenTag[tm.ID] {
			continue
		}
		entries = append(entries, model.RegisterEntry{
			Addr:   eff,
			Group:  "CUSTOM",
			TagID:  tm.ID,
			Label:  tm.Label,
			Type:   tm.Type,
			Dir:    tm.Dir,
			Value:  tags[tm.ID],
			Forced: forced[tm.ID],
		})
	}
	return entries
}

func formatGroupAddr(grp model.RegisterGroup, slot int) string {
	if grp.Prefix == "X" || grp.Prefix == "Y" {
		if s, err := address.FormatMitsubishi(grp.Prefix, uint32(slot)); err == nil {
			return s
		}
	}
	if grp.Radix == 8 && (grp.Prefix == "I" || grp.Prefix == "Q") {
		return fmt.Sprintf("%s%d.%d", grp.Prefix, slot/8, slot%8)
	}
	return fmt.Sprintf("%s%d", grp.Prefix, slot)
}

func defaultFeedbackMode(m string) string {
	if m == "direct" {
		return "direct"
	}
	return "mapped"
}

func boolOf(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}
