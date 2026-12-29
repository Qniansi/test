package plant

import (
	"math"
	"math/rand"
	"sort"

	"plc-sim-platform/server/internal/model"
)

var weightMassMap = map[string]float64{
	"500g": 500,
	"1kg":  1000,
	"2kg":  2000,
}

// Engine 是全平台唯一的物理闭环仿真引擎。
// 它不感知上层 PLCController 是内置虚拟 PLC 还是真实三菱/Modbus/S7 PLC。
type Engine struct {
	state model.PlantState

	// 内部物理积分与状态机
	rng           *rand.Rand
	homing        bool
	moving        bool
	tankIntegral  float64
	heatIntegral  float64
	pwmClock      float64
	lastGrossG    float64
	stableTimer   float64
	weights       map[string]bool
	prevTareCmd   bool
	prevHomeCmd   bool
	prevMoveCmd   bool
	prevServoRst  bool
	prevVfdRst    bool
	prevHeatRst   bool
	manualPourPct float64 // 手动加水干扰脉冲（0~30%/s）
	ambientC      float64
	injectServoAlm int
	injectVfdFault int
}

func New() *Engine {
	e := &Engine{
		rng:      rand.New(rand.NewSource(42)),
		weights:  map[string]bool{},
		ambientC: 25.0,
	}
	e.Reset()
	return e
}

func (e *Engine) Reset() {
	e.homing = false
	e.moving = false
	e.tankIntegral = 0
	e.heatIntegral = 0
	e.pwmClock = 0
	e.lastGrossG = 0
	e.stableTimer = 2
	e.weights = map[string]bool{"500g": false, "1kg": false, "2kg": false}
	e.manualPourPct = 0
	e.injectServoAlm = 0
	e.injectVfdFault = 0
	e.state = model.PlantState{
		LampPwr: false,
		Servo: model.ServoState{
			Enabled:     false,
			Homed:       true,
			PosMm:       200,
			TargetMm:    200,
			SpeedSetMms: 80,
			GearRatio:   1.0,
			SoftMinMm:   10,
			SoftMaxMm:   390,
		},
		Vfd: model.VfdState{
			FreqSet: 25.0,
		},
		Tank: model.TankState{
			LevelPct: 40.0,
			Setpoint: 60.0,
			DrainPct: 0.0,
			Kp:       3.2,
			Ki:       0.25,
			Kd:       0.4,
		},
		Weigh: model.WeighState{
			WeightsOn: []string{},
			ThreshG:   2500.0,
			Stable:    true,
		},
		Heat: model.HeatState{
			TempC:      25.0,
			SetpointC:  65.0,
			MaxTempC:   120.0,
			ManualDuty: 50.0,
		},
	}
	e.recomputeWeigh(0)
}

func (e *Engine) State() model.PlantState {
	cp := e.state
	cp.Weigh.WeightsOn = append([]string{}, e.state.Weigh.WeightsOn...)
	cp.Alarms = append([]string{}, e.state.Alarms...)
	return cp
}

// 以下是物理世界直接交互方法（相当于人在现场按急停、遮光栅、加砝码、手动倒水、注入故障）。
func (e *Engine) SetEStop(v bool)         { e.state.EStop = v }
func (e *Engine) SetCurtainTrip(v bool)   { e.state.CurtainTrip = v }
func (e *Engine) SetModeAuto(v bool)      { e.state.ModeAuto = v }
func (e *Engine) SetSlotPhoto(v bool)     { e.state.SlotPhoto = v }
func (e *Engine) SetLimitSwitch(v bool)   { e.state.LimitSwitch = v }
func (e *Engine) SetOrangeBtn(v bool)     { e.state.OrangeBtn = v }
func (e *Engine) SetVfdSTO(v bool)        { e.state.Vfd.STO = v }
func (e *Engine) InjectVfdFault(code int) { e.injectVfdFault = code }
func (e *Engine) InjectServoAlm(code int) { e.injectServoAlm = code }
func (e *Engine) SetManualPour(pct float64) {
	if pct < 0 {
		pct = 0
	}
	if pct > 40 {
		pct = 40
	}
	e.manualPourPct = pct
}
func (e *Engine) SetTankDrain(pct float64) {
	e.state.Tank.DrainPct = clamp(pct, 0, 100)
}
func (e *Engine) SetTankPID(kp, ki, kd float64) {
	e.state.Tank.Kp = kp
	e.state.Tank.Ki = ki
	e.state.Tank.Kd = kd
}
func (e *Engine) SetServoSoftLimits(minMm, maxMm float64) {
	e.state.Servo.SoftMinMm = clamp(minMm, 0, 390)
	e.state.Servo.SoftMaxMm = clamp(maxMm, 10, 400)
}
func (e *Engine) ToggleWeight(name string, on bool) {
	if _, ok := weightMassMap[name]; ok {
		e.weights[name] = on
	}
}
func (e *Engine) TareNow() {
	e.state.Weigh.TareG = e.state.Weigh.GrossG
	e.state.Weigh.NetG = 0
}
func (e *Engine) ResetFaults() {
	e.injectServoAlm = 0
	e.injectVfdFault = 0
	e.state.Servo.AlarmCode = 0
	e.state.Vfd.FaultCode = 0
	e.state.Heat.OverTemp = false
	e.state.EStop = false
}
func (e *Engine) SetWeightThreshold(g float64) {
	e.state.Weigh.ThreshG = clamp(g, 100, 5000)
}

// Step 按固定步长 dt 秒推进全部物理对象模型（兼容既有单测），并返回语义传感器反馈 map。
func (e *Engine) Step(dt float64, out map[string]any) map[string]any {
	return e.StepSelective(dt, out, map[string]bool{
		"plc": true, "servo": true, "vfd": true, "liquid": true, "weighing": true, "heating": true,
	})
}

// StepSelective 仅推进 enabled 为 true 的子模块并返回这些模块的语义反馈点位。
// 未启用模块保持上次物理状态冻结、速度/功率归零，也不向 PLC 写回反馈。
func (e *Engine) StepSelective(dt float64, out map[string]any, enabled map[string]bool) map[string]any {
	if dt <= 0 {
		dt = 0.05
	}
	e.state.Alarms = nil
	safeStop := e.state.EStop || e.state.CurtainTrip
	if e.state.EStop {
		e.state.Alarms = append(e.state.Alarms, "急停按钮触发")
	}
	if e.state.CurtainTrip {
		e.state.Alarms = append(e.state.Alarms, "安全光栅遮挡")
	}

	inputs := map[string]any{}

	// === 1. 伺服驱动器 & 丝杆滑台 ===
	if enabled["servo"] {
		e.stepServo(dt, out, safeStop)
		inputs["di_lim_l"] = e.state.Servo.LimitLeft
		inputs["di_lim_r"] = e.state.Servo.LimitRight
		inputs["axis_pos_mm"] = round2(e.state.Servo.PosMm)
		inputs["axis_vel_mms"] = round2(e.state.Servo.VelMms)
		inputs["axis_pulse_cnt"] = e.state.Servo.PulseCount
		inputs["axis_alm_code"] = e.state.Servo.AlarmCode
	} else {
		e.state.Servo.VelMms = 0
		e.state.Servo.Servo2Rpm = 0
	}

	// === 2. 变频器 & 三相异步电动机 ===
	if enabled["vfd"] {
		e.stepVfd(dt, out, safeStop)
		inputs["vfd_sto_active"] = e.state.Vfd.STO
		inputs["vfd_freq_fb"] = round2(e.state.Vfd.FreqFb)
		inputs["vfd_rpm_fb"] = round2(e.state.Vfd.RpmFb)
		inputs["vfd_fault_code"] = e.state.Vfd.FaultCode
	} else {
		e.state.Vfd.Running = false
		e.state.Vfd.CurrentA = 0
	}

	// === 3. 液位传感器透明水箱 ===
	if enabled["liquid"] {
		e.stepTank(dt, out, safeStop)
		inputs["tank_hi_sw"] = e.state.Tank.HighSwitch
		inputs["tank_lo_sw"] = e.state.Tank.LowSwitch
		inputs["tank_pump_on"] = e.state.Tank.PumpOn
		inputs["tank_level_pct"] = round2(e.state.Tank.LevelPct)
	} else {
		e.state.Tank.PumpOn = false
		e.state.Tank.PidOutput = 0
	}

	// === 4. 称重模块 ===
	if enabled["weighing"] {
		e.stepWeigh(dt, out)
		inputs["weigh_stable"] = e.state.Weigh.Stable
		inputs["weigh_over_alm"] = e.state.Weigh.OverAlarm
		inputs["weigh_gross_g"] = round2(e.state.Weigh.GrossG)
		inputs["weigh_net_g"] = round2(e.state.Weigh.NetG)
		inputs["weigh_tare_g"] = round2(e.state.Weigh.TareG)
	}

	// === 5. 小型加热模块 & SSR ===
	if enabled["heating"] {
		e.stepHeat(dt, out, safeStop)
		inputs["heat_ot_alm"] = e.state.Heat.OverTemp
		inputs["heat_temp_c"] = round2(e.state.Heat.TempC)
		inputs["heat_ssr_duty"] = round2(e.state.Heat.DutyPct)
	} else {
		e.state.Heat.SSROn = false
		e.state.Heat.PowerW = 0
		e.state.Heat.DutyPct = 0
	}

	// === 6. PLC 主控与警示灯聚合 ===
	if enabled["plc"] {
		hasAlarm := len(e.state.Alarms) > 0
		anyRun := e.state.Vfd.Running || math.Abs(e.state.Servo.VelMms) > 0.5 || e.state.Tank.PumpOn || e.state.Heat.SSROn
		e.state.LampPwr = getBool(out, "do_lamp_pwr", true)
		e.state.LampAlm = hasAlarm || getBool(out, "do_lamp_alm", false)
		e.state.LampWarn = e.state.Vfd.STO || e.state.Tank.HighSwitch || e.state.Tank.LowSwitch || e.state.Servo.SoftLimitHit || getBool(out, "do_lamp_warn", false)
		e.state.LampRun = !hasAlarm && (anyRun || getBool(out, "do_lamp_run", false))
		e.state.Buzzer = hasAlarm || getBool(out, "do_buzzer", false)

		inputs["di_estop"] = e.state.EStop
		inputs["di_curtain_trip"] = e.state.CurtainTrip
		inputs["di_mode_auto"] = e.state.ModeAuto
		inputs["di_orange_btn"] = e.state.OrangeBtn
		inputs["di_slot_photo"] = e.state.SlotPhoto
		inputs["di_limit_sw"] = e.state.LimitSwitch
	} else {
		e.state.LampPwr = false
		e.state.LampRun = false
		e.state.LampWarn = false
		e.state.LampAlm = false
		e.state.Buzzer = false
	}

	return inputs
}

func (e *Engine) stepServo(dt float64, out map[string]any, safeStop bool) {
	s := &e.state.Servo
	rst := getBool(out, "axis_cmd_reset", false)
	if rst && !e.prevServoRst {
		e.injectServoAlm = 0
		s.AlarmCode = 0
	}
	e.prevServoRst = rst
	if e.injectServoAlm != 0 {
		s.AlarmCode = e.injectServoAlm
	}
	s.Enabled = getBool(out, "axis_cmd_enable", true) && !safeStop && s.AlarmCode == 0
	s.Mode = getInt(out, "axis_mode", s.Mode)
	spd := getFloat(out, "axis_speed_mms", s.SpeedSetMms)
	if spd > 0 {
		s.SpeedSetMms = clamp(spd, 5, 200)
	}
	gear := getFloat(out, "axis_gear_ratio", s.GearRatio)
	if gear > 0 {
		s.GearRatio = clamp(gear, 0.2, 5.0)
	}
	tgt := getFloat(out, "axis_target_mm", s.TargetMm)
	s.TargetMm = clamp(tgt, 0, 400)

	homeCmd := getBool(out, "axis_cmd_home", false)
	moveCmd := getBool(out, "axis_cmd_move", false)
	if homeCmd && !e.prevHomeCmd {
		e.homing = true
		e.moving = false
	}
	if moveCmd && !e.prevMoveCmd {
		e.moving = true
		e.homing = false
	}
	e.prevHomeCmd = homeCmd
	e.prevMoveCmd = moveCmd

	jogNeg := getBool(out, "axis_cmd_jog_neg", false)
	jogPos := getBool(out, "axis_cmd_jog_pos", false)

	s.SoftLimitHit = false
	if !s.Enabled {
		s.VelMms = 0
		e.moving = false
		e.homing = false
		s.Servo2Rpm = 0
		if s.AlarmCode != 0 {
			e.state.Alarms = append(e.state.Alarms, "伺服驱动器报警")
		}
		return
	}

	effSpeed := s.SpeedSetMms * s.GearRatio
	var desiredVel float64
	switch {
	case jogNeg && !jogPos:
		e.moving = false
		e.homing = false
		desiredVel = -effSpeed * 0.6
	case jogPos && !jogNeg:
		e.moving = false
		e.homing = false
		desiredVel = effSpeed * 0.6
	case e.homing:
		err := 0.0 - s.PosMm
		if math.Abs(err) <= 0.3 {
			s.PosMm = 0
			s.Homed = true
			e.homing = false
			desiredVel = 0
		} else {
			desiredVel = -clamp(effSpeed*0.7, 10, 120)
		}
	case e.moving:
		clampedTarget := clamp(s.TargetMm, s.SoftMinMm, s.SoftMaxMm)
		if math.Abs(s.TargetMm-clampedTarget) > 0.01 {
			s.SoftLimitHit = true
		}
		err := clampedTarget - s.PosMm
		if math.Abs(err) <= 0.15 {
			// 重复定位精度 ±0.02mm 模拟
			jitter := (e.rng.Float64()*2 - 1) * 0.02
			s.PosMm = clamp(clampedTarget+jitter, 0, 400)
			e.moving = false
			desiredVel = 0
		} else {
			dir := 1.0
			if err < 0 {
				dir = -1.0
			}
			desiredVel = dir * math.Min(effSpeed, math.Abs(err)*6+8)
		}
	default:
		desiredVel = 0
	}

	s.VelMms = desiredVel
	next := s.PosMm + desiredVel*dt
	if next <= 0 {
		next = 0
		s.VelMms = 0
		e.homing = false
		e.moving = false
	} else if next >= 400 {
		next = 400
		s.VelMms = 0
		e.moving = false
	}
	if (jogNeg && next <= s.SoftMinMm) || (jogPos && next >= s.SoftMaxMm) {
		s.SoftLimitHit = true
	}
	s.PosMm = next
	s.LimitLeft = s.PosMm <= 1.5
	s.LimitRight = s.PosMm >= 398.5
	// 导程 5mm, 10000 pulse/rev -> 2000 pulse/mm
	s.PulseCount = int(math.Round(s.PosMm * 2000))
	s.MotorAngle += (s.VelMms / 5.0) * 2 * math.Pi * dt
	// 第 2 台伺服按电子齿轮比随动
	s.Servo2Rpm = (s.VelMms / 5.0) * 60.0 * s.GearRatio
}

func (e *Engine) stepVfd(dt float64, out map[string]any, safeStop bool) {
	v := &e.state.Vfd
	rst := getBool(out, "vfd_cmd_reset", false)
	if rst && !e.prevVfdRst {
		e.injectVfdFault = 0
		v.FaultCode = 0
	}
	e.prevVfdRst = rst
	if e.injectVfdFault != 0 {
		v.FaultCode = e.injectVfdFault
	}
	v.CtrlMode = getInt(out, "vfd_ctrl_mode", v.CtrlMode)
	v.FreqSet = clamp(getFloat(out, "vfd_freq_set", v.FreqSet), 0.2, 400)

	fwd := getBool(out, "vfd_cmd_fwd", false)
	rev := getBool(out, "vfd_cmd_rev", false)

	var targetFreq float64
	if safeStop || v.STO || v.FaultCode != 0 {
		v.Running = false
		v.Direction = 0
		targetFreq = 0
		if v.FaultCode != 0 {
			e.state.Alarms = append(e.state.Alarms, "变频器故障保护")
		}
		if v.STO {
			e.state.Alarms = append(e.state.Alarms, "变频器 STO 安全停止激活")
		}
	} else if fwd && !rev {
		v.Running = true
		v.Direction = 1
		targetFreq = v.FreqSet
	} else if rev && !fwd {
		v.Running = true
		v.Direction = -1
		targetFreq = -v.FreqSet
	} else {
		v.Running = false
		v.Direction = 0
		targetFreq = 0
	}

	curSigned := v.FreqFb
	if v.Direction == -1 && curSigned > 0 {
		curSigned = -curSigned
	}
	// 加减速斜坡：40 Hz/s
	maxStep := 40.0 * dt
	diff := targetFreq - curSigned
	if math.Abs(diff) <= maxStep {
		curSigned = targetFreq
	} else if diff > 0 {
		curSigned += maxStep
	} else {
		curSigned -= maxStep
	}

	if v.STO {
		// STO 切断输出转矩，自由滑停更快
		curSigned *= math.Max(0, 1-2.5*dt)
	}
	v.FreqFb = math.Abs(curSigned)
	if v.FreqFb < 0.05 && !v.Running {
		v.FreqFb = 0
		v.RpmFb = 0
		v.CurrentA = 0
	} else {
		// 50Hz -> 1400 rpm (4极异步电机额定滑差)
		v.RpmFb = (curSigned / 50.0) * 1400.0
		v.CurrentA = 0.12 + math.Min(0.8, (v.FreqFb/50.0)*0.32)
		v.RotorRad += (v.RpmFb / 60.0) * 2 * math.Pi * dt
	}
}

func (e *Engine) stepTank(dt float64, out map[string]any, safeStop bool) {
	tk := &e.state.Tank
	tk.PidAuto = getBool(out, "tank_pid_auto", tk.PidAuto)
	tk.Setpoint = clamp(getFloat(out, "tank_sp_pct", tk.Setpoint), 0, 100)
	tk.DrainPct = clamp(getFloat(out, "tank_drain_pct", tk.DrainPct), 0, 100)

	if tk.PidAuto && !safeStop {
		err := tk.Setpoint - tk.LevelPct
		e.tankIntegral = clamp(e.tankIntegral+err*dt, -40, 40)
		u := tk.Kp*err + tk.Ki*e.tankIntegral
		tk.PidOutput = clamp(u, 0, 100)
		tk.PumpOn = tk.PidOutput > 2.0
		tk.ValveIn = tk.PidOutput > 2.0
		tk.ValveOut = err < -4.0
	} else {
		e.tankIntegral = 0
		tk.PidOutput = 0
		tk.PumpOn = !safeStop && getBool(out, "tank_pump_cmd", false)
		tk.ValveIn = !safeStop && (getBool(out, "tank_valve_in_cmd", false) || tk.PumpOn)
		tk.ValveOut = getBool(out, "tank_valve_out_cmd", false)
	}

	inFlow := 0.0
	if tk.PumpOn && tk.ValveIn {
		if tk.PidAuto {
			inFlow = 0.18 * tk.PidOutput // 满输出约 18%/s
		} else {
			inFlow = 12.0
		}
	}
	drainOpen := tk.DrainPct * 0.08
	if tk.ValveOut {
		drainOpen = math.Max(drainOpen, 14.0)
	}
	tk.LevelPct = clamp(tk.LevelPct+(inFlow+e.manualPourPct-drainOpen)*dt, 0, 100)
	tk.HighSwitch = tk.LevelPct >= 85.0
	tk.LowSwitch = tk.LevelPct <= 15.0
	if tk.HighSwitch {
		e.state.Alarms = append(e.state.Alarms, "水箱高液位报警 (≥85%)")
	}
	if tk.LowSwitch {
		e.state.Alarms = append(e.state.Alarms, "水箱低液位报警 (≤15%)")
	}
	if tk.PumpOn {
		tk.PumpRad += 10.0 * dt
	}
}

func (e *Engine) stepWeigh(dt float64, out map[string]any) {
	w := &e.state.Weigh
	w.ThreshG = clamp(getFloat(out, "weigh_thresh_g", w.ThreshG), 100, 5000)
	tareCmd := getBool(out, "weigh_tare_cmd", false)
	if tareCmd && !e.prevTareCmd {
		e.TareNow()
	}
	e.prevTareCmd = tareCmd
	e.recomputeWeigh(dt)
}

func (e *Engine) recomputeWeigh(dt float64) {
	w := &e.state.Weigh
	total := 0.0
	list := make([]string, 0, 3)
	for k, mass := range weightMassMap {
		if e.weights[k] {
			total += mass
			list = append(list, k)
		}
	}
	sort.Strings(list)
	w.WeightsOn = list
	if math.Abs(total-e.lastGrossG) > 0.5 {
		e.stableTimer = 0
		w.Stable = false
	} else {
		e.stableTimer += dt
		if e.stableTimer >= 0.4 {
			w.Stable = true
		}
	}
	e.lastGrossG = total
	// 轻微传感器读数噪点 ±0.2g（稳定后更小）
	noise := (e.rng.Float64()*2 - 1) * 0.2
	w.GrossG = math.Max(0, total+noise)
	if total == 0 {
		w.GrossG = 0
	}
	w.NetG = w.GrossG - w.TareG
	w.OverAlarm = w.GrossG > w.ThreshG || w.NetG > w.ThreshG
	w.TrayDipMm = clamp((w.GrossG/3500.0)*4.5, 0, 5.0)
	if w.OverAlarm {
		e.state.Alarms = append(e.state.Alarms, "称重超重阈值报警")
	}
}

func (e *Engine) stepHeat(dt float64, out map[string]any, safeStop bool) {
	h := &e.state.Heat
	rst := getBool(out, "heat_cmd_reset", false)
	if rst && !e.prevHeatRst && h.TempC < h.MaxTempC-5 {
		h.OverTemp = false
	}
	e.prevHeatRst = rst

	h.PidAuto = getBool(out, "heat_pid_auto", h.PidAuto)
	h.SetpointC = clamp(getFloat(out, "heat_sp_c", h.SetpointC), 25, 180)
	h.MaxTempC = clamp(getFloat(out, "heat_max_c", h.MaxTempC), 50, 200)
	h.ManualDuty = clamp(getFloat(out, "heat_manual_duty", h.ManualDuty), 0, 100)
	h.Enabled = getBool(out, "heat_cmd_on", false) && !safeStop && !h.OverTemp

	if h.Enabled {
		if h.PidAuto {
			err := h.SetpointC - h.TempC
			e.heatIntegral = clamp(e.heatIntegral+err*dt, -30, 30)
			h.DutyPct = clamp(err*4.5+e.heatIntegral*0.6, 0, 100)
		} else {
			e.heatIntegral = 0
			h.DutyPct = h.ManualDuty
		}
	} else {
		e.heatIntegral = 0
		h.DutyPct = 0
	}

	e.pwmClock = math.Mod(e.pwmClock+dt, 1.0)
	h.SSROn = h.Enabled && h.DutyPct > 0 && (e.pwmClock*100.0) < h.DutyPct
	h.PowerW = (h.DutyPct / 100.0) * 300.0

	// 一阶热惯性：满功率 300W 升温约 3.5℃/s，自然散热系数 0.032
	heatRate := (h.PowerW / 300.0) * 3.8
	coolRate := (h.TempC - e.ambientC) * 0.032
	h.TempC = clamp(h.TempC+(heatRate-coolRate)*dt, e.ambientC, 220)

	if h.TempC >= h.MaxTempC {
		h.OverTemp = true
		h.Enabled = false
		h.SSROn = false
		h.DutyPct = 0
		h.PowerW = 0
	}
	if h.OverTemp {
		e.state.Alarms = append(e.state.Alarms, "加热模块过温保护切断")
	}
}

func getBool(m map[string]any, k string, def bool) bool {
	v, ok := m[k]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	default:
		return def
	}
}

func getFloat(m map[string]any, k string, def float64) float64 {
	v, ok := m[k]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	default:
		return def
	}
}

func getInt(m map[string]any, k string, def int) int {
	v, ok := m[k]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(math.Round(x))
	default:
		return def
	}
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
