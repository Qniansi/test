package session

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"plc-sim-platform/server/internal/model"
	"plc-sim-platform/server/internal/plant"
	"plc-sim-platform/server/internal/plcctrl"
	"plc-sim-platform/server/internal/sensorhub"
	"plc-sim-platform/server/internal/store"
)

// SimSession 封装单个学生完全独立的仿真上下文：
// 1 套唯一 PlantEngine + 1 个可插拔 PLCController + 1 份 IOProfile + 1 个 SensorHub。
type SimSession struct {
	ID string

	mu             sync.RWMutex
	plant          *plant.Engine
	ctrl           plcctrl.PLCController
	profile        model.IOProfile
	tagOverrides   map[string]map[string]model.TagAddrPatch // profileId -> tagId -> patch
	enabledModules map[string]bool
	sensors        *sensorhub.Hub
	leaseKey       string
	lastActive     time.Time

	subsMu sync.RWMutex
	subs   map[chan model.StateSnapshot]struct{}

	stopOnce sync.Once
	cancel   context.CancelFunc
	onLease  func(key string)
	st       *store.Store

	sensorListenMu sync.RWMutex
	sensorHooks    map[chan []model.SensorDef]struct{}
}

func newSimSession(id string, profile model.IOProfile, st *store.Store, onLeaseRelease func(string)) *SimSession {
	ctx, cancel := context.WithCancel(context.Background())
	s := &SimSession{
		ID:           id,
		plant:        plant.New(),
		ctrl:         plcctrl.NewVirtual(profile),
		profile:      profile,
		tagOverrides: map[string]map[string]model.TagAddrPatch{},
		enabledModules: map[string]bool{
			"plc":      false,
			"servo":    false,
			"vfd":      false,
			"liquid":   false,
			"weighing": false,
			"heating":  false,
		},
		sensors:     sensorhub.New(),
		lastActive:  time.Now(),
		subs:        map[chan model.StateSnapshot]struct{}{},
		sensorHooks: map[chan []model.SensorDef]struct{}{},
		cancel:      cancel,
		onLease:     onLeaseRelease,
		st:          st,
	}
	go s.loop(ctx)
	return s
}

func (s *SimSession) Touch() {
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
}

func (s *SimSession) LastActive() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastActive
}

func (s *SimSession) Sensors() *sensorhub.Hub { return s.sensors }

func (s *SimSession) SubscriberCount() int {
	s.subsMu.RLock()
	defer s.subsMu.RUnlock()
	return len(s.subs)
}

func (s *SimSession) SetModuleEnabled(module string, enabled bool) error {
	s.Touch()
	s.mu.Lock()
	if _, ok := s.enabledModules[module]; !ok {
		s.mu.Unlock()
		return fmt.Errorf("未知模块: %q", module)
	}
	if s.enabledModules[module] == enabled {
		s.mu.Unlock()
		return nil
	}
	s.enabledModules[module] = enabled
	s.mu.Unlock()
	stateTxt := "停止"
	if enabled {
		stateTxt = "启动"
	}
	s.sensors.AddLog("ui", "set_module_enabled", module, fmt.Sprintf("模块 %s 仿真%s", module, stateTxt), "info")
	return nil
}

// DisableAllActive 在最后一个 WebSocket 断开/刷新时复位全部模块与传感器为停止态（退出即停）。
func (s *SimSession) DisableAllActive() {
	s.mu.Lock()
	for k := range s.enabledModules {
		s.enabledModules[k] = false
	}
	s.mu.Unlock()
	s.sensors.DisableAll()
}

// UpdateTagMappings 仅在本会话内存中更新语义点位地址覆盖（不修改服务器磁盘文件）。
func (s *SimSession) UpdateTagMappings(profileID string, patches map[string]model.TagAddrPatch) {
	s.Touch()
	s.mu.Lock()
	if profileID == "" {
		profileID = s.profile.ID
	}
	if s.tagOverrides[profileID] == nil {
		s.tagOverrides[profileID] = map[string]model.TagAddrPatch{}
	}
	for tagID, patch := range patches {
		s.tagOverrides[profileID][tagID] = patch
		if profileID == s.profile.ID {
			// 若修改的是 3 个工控开关量对应点位，同步更新对应传感器的地址字段
			if sid := sensorIDForLinkTag(s.sensors.Snapshot(), tagID); sid != "" {
				_, _ = s.sensors.UpdateBinding("ui", sid, model.SensorBindingPatch{
					PLCAddr:    patch.Addr,
					DirectAddr: patch.DirectAddr,
					ModbusAddr: patch.ModbusAddr,
				})
			}
		}
	}
	s.syncCtrlProfileLocked()
	s.mu.Unlock()
	s.sensors.AddLog("ui", "update_tag_mappings", profileID, fmt.Sprintf("已更新 %d 条点位地址映射（会话隔离，不写磁盘）", len(patches)), "info")
}

// UpdateSensorBinding 更新单个传感器模型与 PLC 点位绑定（仅会话内存，不写磁盘）。
func (s *SimSession) UpdateSensorBinding(id string, patch model.SensorBindingPatch) error {
	s.Touch()
	sd, err := s.sensors.UpdateBinding("ui", id, patch)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if sd.LinkTagID != "" {
		pid := s.profile.ID
		if s.tagOverrides[pid] == nil {
			s.tagOverrides[pid] = map[string]model.TagAddrPatch{}
		}
		cur := s.tagOverrides[pid][sd.LinkTagID]
		if patch.PLCAddr != nil {
			cur.Addr = patch.PLCAddr
		}
		if patch.DirectAddr != nil {
			cur.DirectAddr = patch.DirectAddr
		}
		if patch.ModbusAddr != nil {
			cur.ModbusAddr = patch.ModbusAddr
		}
		s.tagOverrides[pid][sd.LinkTagID] = cur
	}
	s.syncCtrlProfileLocked()
	s.mu.Unlock()
	return nil
}

// SyncOverrides 在浏览器 WS 建连时将 localStorage 中保存的映射覆盖同步至本隔离会话。
func (s *SimSession) SyncOverrides(profileID string, tagOverrides map[string]map[string]model.TagAddrPatch, sensorOverrides map[string]model.SensorBindingPatch) {
	s.Touch()
	s.mu.Lock()
	if len(tagOverrides) > 0 {
		for pid, rows := range tagOverrides {
			if s.tagOverrides[pid] == nil {
				s.tagOverrides[pid] = map[string]model.TagAddrPatch{}
			}
			for tid, p := range rows {
				s.tagOverrides[pid][tid] = p
			}
		}
	}
	if len(sensorOverrides) > 0 {
		s.sensors.ApplyBindingOverrides(sensorOverrides)
		// 保持 3 个工控开关量与对应 tagOverrides 一致
		pid := s.profile.ID
		if profileID != "" && profileID == pid {
			for _, sd := range s.sensors.Snapshot() {
				if sd.LinkTagID == "" {
					continue
				}
				if p, ok := sensorOverrides[sd.ID]; ok {
					if s.tagOverrides[pid] == nil {
						s.tagOverrides[pid] = map[string]model.TagAddrPatch{}
					}
					cur := s.tagOverrides[pid][sd.LinkTagID]
					if p.PLCAddr != nil {
						cur.Addr = p.PLCAddr
					}
					if p.DirectAddr != nil {
						cur.DirectAddr = p.DirectAddr
					}
					if p.ModbusAddr != nil {
						cur.ModbusAddr = p.ModbusAddr
					}
					s.tagOverrides[pid][sd.LinkTagID] = cur
				}
			}
		}
	}
	s.syncCtrlProfileLocked()
	s.mu.Unlock()
}

func (s *SimSession) syncCtrlProfileLocked() {
	eff := s.effectiveProfileLocked()
	fm := s.ctrl.Status().FeedbackMode
	s.ctrl.ApplyProfile(eff, fm)
}

func (s *SimSession) effectiveProfileLocked() model.IOProfile {
	eff := s.profile
	tags := make([]model.TagMapping, 0, len(s.profile.Tags)+24)
	overrides := s.tagOverrides[s.profile.ID]
	sensors := s.sensors.Snapshot()
	sensorByLink := map[string]model.SensorDef{}
	for _, sd := range sensors {
		if sd.LinkTagID != "" {
			sensorByLink[sd.LinkTagID] = sd
		}
	}
	for _, tm := range s.profile.Tags {
		cp := tm
		if p, ok := overrides[cp.ID]; ok {
			if p.Addr != nil {
				cp.Addr = *p.Addr
			}
			if p.DirectAddr != nil {
				cp.DirectAddr = *p.DirectAddr
			}
			if p.ModbusAddr != nil {
				cp.ModbusAddr = *p.ModbusAddr
			}
		}
		if sd, ok := sensorByLink[cp.ID]; ok {
			if sd.PLCDir == "out" {
				cp.Dir = "out"
			} else {
				cp.Dir = "in"
			}
		}
		tags = append(tags, cp)
	}
	// 追加 20 个智能传感器中已绑定任意 PLC 地址的动态映射
	for _, sd := range sensors {
		if sd.LinkTagID != "" {
			continue
		}
		if sd.PLCAddr == "" && sd.DirectAddr == "" && sd.ModbusAddr == "" {
			continue
		}
		typ := "float"
		if sd.Kind == "bool" {
			typ = "bool"
		}
		dir := sd.PLCDir
		if dir != "out" {
			dir = "in"
		}
		tags = append(tags, model.TagMapping{
			ID:         "sensor:" + sd.ID,
			Label:      sd.Name,
			Type:       typ,
			Dir:        dir,
			Addr:       sd.PLCAddr,
			DirectAddr: sd.DirectAddr,
			ModbusAddr: sd.ModbusAddr,
			Module:     "sensor:" + sd.ID,
		})
	}
	eff.Tags = tags
	return eff
}

func (s *SimSession) activeTagsLocked(eff model.IOProfile, fm string, sensors []model.SensorDef) map[string]bool {
	active := map[string]bool{
		"__mod_plc": s.enabledModules["plc"],
	}
	for _, tm := range eff.Tags {
		if tm.Module != "" && s.enabledModules[tm.Module] {
			active[tm.ID] = true
		} else if tm.Module == "" && s.enabledModules["plc"] {
			active[tm.ID] = true
		}
	}
	for _, sd := range sensors {
		if !sd.Enabled {
			continue
		}
		key := "sensor:" + sd.ID
		if sd.LinkTagID != "" {
			key = sd.LinkTagID
		}
		if sd.EffectivePLCAddr(fm) != "" || sd.ModbusAddr != "" {
			active[key] = true
		}
	}
	return active
}

func (s *SimSession) enabledModulesCopyLocked() map[string]bool {
	cp := make(map[string]bool, len(s.enabledModules))
	for k, v := range s.enabledModules {
		cp[k] = v
	}
	return cp
}

func sensorIDForLinkTag(sensors []model.SensorDef, tagID string) string {
	for _, sd := range sensors {
		if sd.LinkTagID == tagID {
			return sd.ID
		}
	}
	return ""
}

func (s *SimSession) Subscribe() (chan model.StateSnapshot, func()) {
	ch := make(chan model.StateSnapshot, 2)
	s.subsMu.Lock()
	s.subs[ch] = struct{}{}
	s.subsMu.Unlock()
	return ch, func() {
		s.subsMu.Lock()
		if _, ok := s.subs[ch]; ok {
			delete(s.subs, ch)
			close(ch)
		}
		s.subsMu.Unlock()
	}
}

func (s *SimSession) SubscribeSensors() (chan []model.SensorDef, func()) {
	ch := make(chan []model.SensorDef, 8)
	s.sensorListenMu.Lock()
	s.sensorHooks[ch] = struct{}{}
	s.sensorListenMu.Unlock()
	return ch, func() {
		s.sensorListenMu.Lock()
		if _, ok := s.sensorHooks[ch]; ok {
			delete(s.sensorHooks, ch)
			close(ch)
		}
		s.sensorListenMu.Unlock()
	}
}

func (s *SimSession) AttachBridge(conn *websocket.Conn) error {
	s.Touch()
	s.mu.Lock()
	defer s.mu.Unlock()
	rc, ok := s.ctrl.(*plcctrl.RelayController)
	if !ok {
		rc = plcctrl.NewRelay(s.profile)
		_ = s.ctrl.Close()
		s.ctrl = rc
	}
	rc.AttachBridge(conn)
	s.sensors.AddLog("system", "bridge_attach", "plc-bridge", "透明本地桥接 plc-bridge.exe 已接入本会话", "info")
	return nil
}

func (s *SimSession) loop(ctx context.Context) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	tickCount := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickCount++
			snap, changedSensors := s.StepOnce(0.05)
			// 广播给 WS 订阅者（每 tick 20Hz）
			if tickCount%2 == 0 {
				// 10Hz 推 UI 快照既流畅又省带宽
				s.subsMu.RLock()
				for ch := range s.subs {
					select {
					case ch <- snap:
					default:
					}
				}
				s.subsMu.RUnlock()
			}
			if len(changedSensors) > 0 {
				s.sensorListenMu.RLock()
				for ch := range s.sensorHooks {
					select {
					case ch <- changedSensors:
					default:
					}
				}
				s.sensorListenMu.RUnlock()
			}
		}
	}
}

// StepOnce 执行严格统一的单一闭环流水线：ReadOutputs -> PlantEngine.StepSelective -> WriteInputs。
// 仅推进已启用模块与已启用传感器，未启用项不读写 PLC。
func (s *SimSession) StepOnce(dt float64) (model.StateSnapshot, []model.SensorDef) {
	changed := s.sensors.Tick(dt)
	sensors := s.sensors.Snapshot()

	s.mu.RLock()
	ctrl := s.ctrl
	fm := ctrl.Status().FeedbackMode
	effProf := s.effectiveProfileLocked()
	activeTags := s.activeTagsLocked(effProf, fm, sensors)
	enabledMods := s.enabledModulesCopyLocked()
	s.mu.RUnlock()

	ctrl.SetActiveTags(activeTags)

	// 1. 从控制器（虚拟 / SLMP / Modbus / 透传）读取已启用点位的输出命令
	outputs, _ := ctrl.ReadOutputs(context.Background())

	// 2. 若某已启用传感器的方向设为 "out"(PLC→传感器)，由统一输出值回写该传感器
	for _, sd := range sensors {
		if !sd.Enabled || sd.PLCDir != "out" {
			continue
		}
		key := "sensor:" + sd.ID
		if sd.LinkTagID != "" {
			key = sd.LinkTagID
		}
		if v, ok := outputs[key]; ok {
			s.sensors.SetValueFromPLC(sd.ID, v)
		}
	}

	// 3. 同步已启用的 3 个工控开关量传感器到物理安全联锁状态
	for _, sd := range sensors {
		if !sd.Enabled || sd.LinkTagID == "" || sd.PLCDir == "out" {
			continue
		}
		bv := boolFrom(sd.Value)
		switch sd.ID {
		case "safety_curtain":
			s.plant.SetCurtainTrip(bv)
		case "slot_photo_switch":
			s.plant.SetSlotPhoto(bv)
		case "limit_switch_mod":
			s.plant.SetLimitSwitch(bv)
		}
	}

	// 4. 推进唯一物理闭环引擎（仅步进 enabledModules[m]==true 的模块）
	inputs := s.plant.StepSelective(dt, outputs, enabledMods)

	// 5. 收集已启用且方向为 "in"(传感器→PLC) 的传感器输出并入 inputs
	sensorsAfter := s.sensors.Snapshot()
	for _, sd := range sensorsAfter {
		if !sd.Enabled || sd.PLCDir == "out" {
			continue
		}
		if sd.EffectivePLCAddr(fm) == "" && sd.ModbusAddr == "" {
			continue
		}
		key := "sensor:" + sd.ID
		if sd.LinkTagID != "" {
			key = sd.LinkTagID
		}
		inputs[key] = sd.Value
	}

	// 6. 将语义反馈写回控制器（受 feedbackEnabled 与 activeTags 双重控制）
	_ = ctrl.WriteInputs(context.Background(), inputs)

	// 7. 组装统一快照（虚拟/真机完全相同结构）
	plantState := s.plant.State()
	tags, forced := ctrl.SnapshotTags()
	regs := ctrl.BuildRegisters(effProf, plantState)
	snap := model.StateSnapshot{
		SessionID:      s.ID,
		TS:             time.Now().UnixMilli(),
		Status:         ctrl.Status(),
		Profile:        effProf,
		EnabledModules: enabledMods,
		Tags:           tags,
		Forced:         forced,
		Registers:      regs,
		Plant:          plantState,
		Sensors:        sensorsAfter,
		Logs:           s.sensors.Logs(60),
	}
	return snap, changed
}

func (s *SimSession) Snapshot() model.StateSnapshot {
	s.mu.RLock()
	ctrl := s.ctrl
	effProf := s.effectiveProfileLocked()
	enabledMods := s.enabledModulesCopyLocked()
	s.mu.RUnlock()
	ps := s.plant.State()
	tags, forced := ctrl.SnapshotTags()
	return model.StateSnapshot{
		SessionID:      s.ID,
		TS:             time.Now().UnixMilli(),
		Status:         ctrl.Status(),
		Profile:        effProf,
		EnabledModules: enabledMods,
		Tags:           tags,
		Forced:         forced,
		Registers:      ctrl.BuildRegisters(effProf, ps),
		Plant:          ps,
		Sensors:        s.sensors.Snapshot(),
		Logs:           s.sensors.Logs(60),
	}
}

func (s *SimSession) SwitchController(cfg model.ControllerConfig, acquireLease func(key string) error) error {
	s.Touch()
	prof := s.profile
	if cfg.ProfileID != "" && s.st != nil {
		loaded, err := s.st.LoadIOProfile(cfg.ProfileID)
		if err != nil {
			return err
		}
		prof = loaded
	}

	mode := cfg.Mode
	if mode == "" {
		mode = "virtual"
	}

	// 非 virtual 模式申请独占租约锁（防止两个学生连同一台真机冲突）
	var newLease string
	if mode == "slmp3e" || mode == "modbus-tcp" || mode == "bridge-relay" {
		if cfg.Host == "" {
			return fmt.Errorf("请填写目标 PLC IP 地址")
		}
		port := cfg.Port
		if port <= 0 {
			if mode == "modbus-tcp" {
				port = 502
			} else {
				port = 5007
			}
		}
		newLease = fmt.Sprintf("%s://%s:%d", mode, cfg.Host, port)
		if acquireLease != nil {
			if err := acquireLease(newLease); err != nil {
				return err
			}
		}
	}

	s.mu.Lock()
	oldCtrl := s.ctrl
	oldLease := s.leaseKey
	var next plcctrl.PLCController
	switch mode {
	case "virtual":
		next = plcctrl.NewVirtual(prof)
	case "slmp3e", "modbus-tcp":
		next = plcctrl.NewRemote(mode, prof)
	case "bridge-relay":
		if existing, ok := oldCtrl.(*plcctrl.RelayController); ok {
			next = existing
		} else {
			next = plcctrl.NewRelay(prof)
		}
	default:
		s.mu.Unlock()
		if newLease != "" && s.onLease != nil {
			s.onLease(newLease)
		}
		return fmt.Errorf("不支持的控制器模式: %q", mode)
	}
	s.mu.Unlock()

	if err := next.Connect(context.Background(), cfg, prof); err != nil {
		if newLease != "" && s.onLease != nil && newLease != oldLease {
			s.onLease(newLease)
		}
		return err
	}

	s.mu.Lock()
	if oldCtrl != nil && oldCtrl != next {
		_ = oldCtrl.Close()
	}
	if oldLease != "" && oldLease != newLease && s.onLease != nil {
		s.onLease(oldLease)
	}
	s.ctrl = next
	s.profile = prof
	s.leaseKey = newLease
	s.syncCtrlProfileLocked()
	s.mu.Unlock()

	s.sensors.AddLog("ui", "switch_controller", mode, fmt.Sprintf("切换控制器: %s (档案=%s, 反馈=%s)", mode, prof.ID, cfg.FeedbackMode), "info")
	return nil
}

func (s *SimSession) SetFeedback(enabled bool, feedbackMode string) {
	s.Touch()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctrl.SetFeedbackEnabled(enabled)
	if feedbackMode != "" {
		s.ctrl.ApplyProfile(s.effectiveProfileLocked(), feedbackMode)
	}
	s.sensors.AddLog("ui", "set_feedback", "feedback", fmt.Sprintf("双向闭环=%v, 反馈区=%s", enabled, feedbackMode), "info")
}

func (s *SimSession) ApplyProfile(prof model.IOProfile) {
	s.Touch()
	s.mu.Lock()
	s.profile = prof
	s.ctrl.ApplyProfile(s.effectiveProfileLocked(), prof.FeedbackMode)
	s.mu.Unlock()
	s.sensors.AddLog("ui", "apply_profile", prof.ID, fmt.Sprintf("已切换地址档案: %s", prof.Name), "info")
}

func (s *SimSession) SetPreset(preset string) error {
	s.Touch()
	s.mu.RLock()
	ctrl := s.ctrl
	s.mu.RUnlock()
	if err := ctrl.SetPreset(preset); err != nil {
		return err
	}
	s.sensors.AddLog("ui", "set_preset", preset, "切换预设实训逻辑包: "+preset, "info")
	return nil
}

func (s *SimSession) ForceTag(tagID string, val any, locked bool) error {
	s.Touch()
	s.mu.RLock()
	ctrl := s.ctrl
	s.mu.RUnlock()
	if err := ctrl.ForceTag(tagID, val, locked); err != nil {
		return err
	}
	s.sensors.AddLog("ui", "force_tag", tagID, fmt.Sprintf("强制=%v 值=%v", locked, val), "info")
	return nil
}

func (s *SimSession) WriteOutput(tagID string, val any) error {
	s.Touch()
	s.mu.RLock()
	ctrl := s.ctrl
	s.mu.RUnlock()
	return ctrl.WriteOutput(tagID, val)
}

func (s *SimSession) HandlePlantAction(action string, payload map[string]any) error {
	s.Touch()
	switch action {
	case "estop":
		v := boolFrom(payload["value"])
		s.plant.SetEStop(v)
		s.sensors.AddLog("ui", "estop", "di_estop", fmt.Sprintf("急停=%v", v), severityIf(v, "alarm"))
	case "curtain_trip":
		v := boolFrom(payload["value"])
		s.plant.SetCurtainTrip(v)
		_, _ = s.sensors.SetValue("ui", "safety_curtain", v)
	case "slot_photo":
		v := boolFrom(payload["value"])
		s.plant.SetSlotPhoto(v)
		_, _ = s.sensors.SetValue("ui", "slot_photo_switch", v)
	case "limit_sw":
		v := boolFrom(payload["value"])
		s.plant.SetLimitSwitch(v)
		_, _ = s.sensors.SetValue("ui", "limit_switch_mod", v)
	case "mode_auto":
		s.plant.SetModeAuto(boolFrom(payload["value"]))
	case "orange_btn":
		s.plant.SetOrangeBtn(boolFrom(payload["value"]))
	case "vfd_sto":
		v := boolFrom(payload["value"])
		s.plant.SetVfdSTO(v)
		s.sensors.AddLog("ui", "vfd_sto", "vfd", fmt.Sprintf("STO=%v", v), severityIf(v, "warn"))
	case "vfd_fault":
		code := int(floatFrom(payload["code"]))
		s.plant.InjectVfdFault(code)
		s.sensors.AddLog("ui", "vfd_fault", "vfd", fmt.Sprintf("注入变频器故障码: %d", code), severityIf(code != 0, "alarm"))
	case "servo_alarm":
		code := int(floatFrom(payload["code"]))
		s.plant.InjectServoAlm(code)
		s.sensors.AddLog("ui", "servo_alarm", "servo", fmt.Sprintf("注入伺服报警码: %d", code), severityIf(code != 0, "alarm"))
	case "servo_soft_limits":
		s.plant.SetServoSoftLimits(floatFrom(payload["min"]), floatFrom(payload["max"]))
	case "manual_pour":
		s.plant.SetManualPour(floatFrom(payload["value"]))
	case "tank_drain":
		s.plant.SetTankDrain(floatFrom(payload["value"]))
		_ = s.WriteOutput("tank_drain_pct", floatFrom(payload["value"]))
	case "tank_pid":
		s.plant.SetTankPID(floatFrom(payload["kp"]), floatFrom(payload["ki"]), floatFrom(payload["kd"]))
	case "toggle_weight":
		name := fmt.Sprint(payload["name"])
		on := boolFrom(payload["on"])
		s.plant.ToggleWeight(name, on)
		s.sensors.AddLog("ui", "weight", name, fmt.Sprintf("砝码 %s 放置=%v", name, on), "info")
	case "tare":
		s.plant.TareNow()
		s.sensors.AddLog("ui", "tare", "weighing", "称重去皮执行", "info")
	case "weight_thresh":
		g := floatFrom(payload["value"])
		s.plant.SetWeightThreshold(g)
		_ = s.WriteOutput("weigh_thresh_g", g)
	case "reset_faults":
		s.plant.ResetFaults()
		s.sensors.AddLog("ui", "reset_faults", "system", "全局故障复位", "info")
	case "reset_plant":
		s.plant.Reset()
		s.sensors.AddLog("ui", "reset_plant", "system", "物理模型状态已重置", "info")
	default:
		return fmt.Errorf("未知物理操作: %q", action)
	}
	return nil
}

func (s *SimSession) Stop() {
	s.stopOnce.Do(func() {
		s.cancel()
		s.mu.Lock()
		lease := s.leaseKey
		s.leaseKey = ""
		_ = s.ctrl.Close()
		s.mu.Unlock()
		if lease != "" && s.onLease != nil {
			s.onLease(lease)
		}
		s.subsMu.Lock()
		for ch := range s.subs {
			close(ch)
			delete(s.subs, ch)
		}
		s.subsMu.Unlock()
	})
}

// Manager 负责多学生会话隔离、真机 IP:Port 租约锁与空闲超时自动回收。
type Manager struct {
	mu          sync.Mutex
	sessions    map[string]*SimSession
	leases      map[string]string // targetKey -> sessionID
	st          *store.Store
	idleTimeout time.Duration
	defaultProf model.IOProfile
}

func NewManager(st *store.Store, defaultProfile model.IOProfile, idleTimeout time.Duration) *Manager {
	if idleTimeout <= 0 {
		idleTimeout = 10 * time.Minute
	}
	m := &Manager{
		sessions:    map[string]*SimSession{},
		leases:      map[string]string{},
		st:          st,
		idleTimeout: idleTimeout,
		defaultProf: defaultProfile,
	}
	go m.reaper()
	return m
}

func (m *Manager) GetOrCreate(id string) *SimSession {
	if id == "" {
		id = "default"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[id]; ok {
		s.Touch()
		return s
	}
	s := newSimSession(id, m.defaultProf, m.st, func(leaseKey string) {
		m.mu.Lock()
		if m.leases[leaseKey] == id {
			delete(m.leases, leaseKey)
		}
		m.mu.Unlock()
	})
	m.sessions[id] = s
	log.Printf("[session] created id=%s (active=%d)", id, len(m.sessions))
	return s
}

func (m *Manager) AcquireLease(targetKey, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if owner, ok := m.leases[targetKey]; ok && owner != sessionID {
		return fmt.Errorf("设备 %s 正被另一会话 (%s) 占用，请等待其断开或更换目标 IP", targetKey, owner)
	}
	m.leases[targetKey] = sessionID
	return nil
}

func (m *Manager) Summary() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]map[string]any, 0, len(m.sessions))
	for id, s := range m.sessions {
		list = append(list, map[string]any{
			"id":         id,
			"mode":       s.ctrl.Mode(),
			"lastActive": s.LastActive().UnixMilli(),
			"leaseKey":   s.leaseKey,
		})
	}
	return map[string]any{
		"count":    len(m.sessions),
		"leases":   m.leases,
		"sessions": list,
	}
}

func (m *Manager) reaper() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		var toStop []*SimSession
		m.mu.Lock()
		now := time.Now()
		for id, s := range m.sessions {
			if id == "default" {
				continue
			}
			s.subsMu.RLock()
			subCount := len(s.subs)
			s.subsMu.RUnlock()
			if subCount == 0 && now.Sub(s.LastActive()) > m.idleTimeout {
				delete(m.sessions, id)
				toStop = append(toStop, s)
			}
		}
		m.mu.Unlock()
		for _, s := range toStop {
			log.Printf("[session] reaping idle session id=%s", s.ID)
			s.Stop()
		}
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*SimSession, 0, len(m.sessions))
	for id, s := range m.sessions {
		all = append(all, s)
		delete(m.sessions, id)
	}
	m.leases = map[string]string{}
	m.mu.Unlock()
	for _, s := range all {
		s.Stop()
	}
}

func boolFrom(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func floatFrom(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	default:
		return 0
	}
}

func severityIf(cond bool, sev string) string {
	if cond {
		return sev
	}
	return "info"
}
