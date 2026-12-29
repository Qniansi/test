package model

// LayoutDoc 描述首页 3D 实训台的外置装配配置（与模型/业务代码彻底解耦）。
type LayoutDoc struct {
	Version string       `json:"version"`
	Note    string       `json:"note,omitempty"`
	Cabinet LayoutItem   `json:"cabinet"`
	Items   []LayoutItem `json:"items"`
}

// LayoutItem 描述单个 3D 组件在实训台上的摆放与交互元数据。
type LayoutItem struct {
	ID        string     `json:"id"`
	Model     string     `json:"model"`
	Label     string     `json:"label"`
	SpecNo    string     `json:"specNo,omitempty"`
	CountNote string     `json:"countNote,omitempty"`
	Category  string     `json:"category,omitempty"` // core | power | io | sensor | comm | indicator | static | optional
	Route     string     `json:"route,omitempty"`
	Summary   string     `json:"summary,omitempty"`
	Position  [3]float64 `json:"position"`
	Rotation  [3]float64 `json:"rotation"`
	Scale     float64    `json:"scale"`
	Visible   bool       `json:"visible"`
}

// RegisterGroup 描述品牌档案中的一组软元件/寄存器分区（用于前端监视表动态渲染）。
type RegisterGroup struct {
	Prefix string `json:"prefix"`
	Label  string `json:"label"`
	Radix  int    `json:"radix"` // 8 | 10 | 16
	Kind   string `json:"kind"`  // bit | word
	Count  int    `json:"count"`
	Dir    string `json:"dir"` // in | out | inout | internal
}

// TagMapping 描述单条语义 TagID 到品牌地址的映射关系。
type TagMapping struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Type       string `json:"type"` // bool | int | float
	Dir        string `json:"dir"`  // in (Plant->PLC) | out (PLC->Plant)
	Addr       string `json:"addr"` // mapped 模式安全软元件地址（默认 M100+/D100+）
	DirectAddr string `json:"directAddr,omitempty"`
	ModbusAddr string `json:"modbusAddr,omitempty"`
	Slot       *int   `json:"slot,omitempty"`
	Module     string `json:"module,omitempty"`
}

// EffectiveAddr 根据 feedbackMode 返回当前实际使用的地址。
func (t TagMapping) EffectiveAddr(feedbackMode string) string {
	if feedbackMode == "direct" && t.Dir == "in" && t.DirectAddr != "" {
		return t.DirectAddr
	}
	return t.Addr
}

// IOProfile 定义一套可插拔的 PLC 品牌地址映射档案。
type IOProfile struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Vendor          string          `json:"vendor"`
	DefaultProtocol string          `json:"defaultProtocol"`
	DefaultPort     int             `json:"defaultPort"`
	FeedbackMode    string          `json:"feedbackMode"` // "mapped" | "direct"
	Description     string          `json:"description,omitempty"`
	Groups          []RegisterGroup `json:"groups"`
	Tags            []TagMapping    `json:"tags"`
}

// ControllerConfig 描述当前会话切换 PLCController 的连接参数。
type ControllerConfig struct {
	Mode            string `json:"mode"`                      // "virtual" | "slmp3e" | "modbus-tcp" | "bridge-relay"
	Protocol        string `json:"protocol,omitempty"`        // bridge-relay 内部转发协议
	Host            string `json:"host,omitempty"`
	Port            int    `json:"port,omitempty"`
	UnitID          byte   `json:"unitId,omitempty"`
	TimeoutMs       int    `json:"timeoutMs,omitempty"`
	ProfileID       string `json:"profileId,omitempty"`
	FeedbackMode    string `json:"feedbackMode,omitempty"`    // "mapped" | "direct"
	FeedbackEnabled *bool  `json:"feedbackEnabled,omitempty"` // 双向闭环 vs 仅只读监视
	Preset          string `json:"preset,omitempty"`          // 仅 virtual 控制器使用
}

// ControllerStatus 汇报当前控制器真实运行状态。
type ControllerStatus struct {
	Mode            string `json:"mode"`
	Protocol        string `json:"protocol,omitempty"`
	Connected       bool   `json:"connected"`
	BridgeOnline    bool   `json:"bridgeOnline"`
	Host            string `json:"host,omitempty"`
	Port            int    `json:"port,omitempty"`
	RTTMs           int64  `json:"rttMs"`
	FeedbackEnabled bool   `json:"feedbackEnabled"`
	FeedbackMode    string `json:"feedbackMode"`
	ProfileID       string `json:"profileId"`
	Preset          string `json:"preset,omitempty"`
	ErrorHint       string `json:"errorHint,omitempty"`
}

// ServoState 是滑台与双伺服的物理遥测。
type ServoState struct {
	Enabled      bool    `json:"enabled"`
	Homed        bool    `json:"homed"`
	Mode         int     `json:"mode"` // 0=位置 1=速度 2=扭矩
	PosMm        float64 `json:"posMm"`
	TargetMm     float64 `json:"targetMm"`
	VelMms       float64 `json:"velMms"`
	SpeedSetMms  float64 `json:"speedSetMms"`
	GearRatio    float64 `json:"gearRatio"`
	PulseCount   int     `json:"pulseCount"`
	SoftMinMm    float64 `json:"softMinMm"`
	SoftMaxMm    float64 `json:"softMaxMm"`
	LimitLeft    bool    `json:"limitLeft"`
	LimitRight   bool    `json:"limitRight"`
	SoftLimitHit bool    `json:"softLimitHit"`
	AlarmCode    int     `json:"alarmCode"`
	Servo2Rpm    float64 `json:"servo2Rpm"`
	MotorAngle   float64 `json:"motorAngle"`
}

// VfdState 是变频器与三相异步电动机的物理遥测。
type VfdState struct {
	Running   bool    `json:"running"`
	Direction int     `json:"direction"` // 0=停 1=正转 -1=反转
	CtrlMode  int     `json:"ctrlMode"`  // 0=V/F 1=磁通矢量
	FreqSet   float64 `json:"freqSet"`
	FreqFb    float64 `json:"freqFb"`
	RpmFb     float64 `json:"rpmFb"`
	CurrentA  float64 `json:"currentA"`
	STO       bool    `json:"sto"`
	FaultCode int     `json:"faultCode"` // 0=正常 1=OC过流 2=OV过压 3=OL过载
	RotorRad  float64 `json:"rotorRad"`
}

// TankState 是液位传感器透明水箱的物理遥测。
type TankState struct {
	LevelPct   float64 `json:"levelPct"`
	Setpoint   float64 `json:"setpoint"`
	PumpOn     bool    `json:"pumpOn"`
	ValveIn    bool    `json:"valveIn"`
	ValveOut   bool    `json:"valveOut"`
	DrainPct   float64 `json:"drainPct"`
	PidAuto    bool    `json:"pidAuto"`
	PidOutput  float64 `json:"pidOutput"`
	Kp         float64 `json:"kp"`
	Ki         float64 `json:"ki"`
	Kd         float64 `json:"kd"`
	HighSwitch bool    `json:"highSwitch"`
	LowSwitch  bool    `json:"lowSwitch"`
	PumpRad    float64 `json:"pumpRad"`
}

// WeighState 是称重模块的物理遥测。
type WeighState struct {
	WeightsOn []string `json:"weightsOn"` // ["500g", "1kg", "2kg"]
	GrossG    float64  `json:"grossG"`
	TareG     float64  `json:"tareG"`
	NetG      float64  `json:"netG"`
	ThreshG   float64  `json:"threshG"`
	Stable    bool     `json:"stable"`
	OverAlarm bool     `json:"overAlarm"`
	TrayDipMm float64  `json:"trayDipMm"`
}

// HeatState 是小型加热模块与 SSR 的物理遥测。
type HeatState struct {
	Enabled    bool    `json:"enabled"`
	PidAuto    bool    `json:"pidAuto"`
	TempC      float64 `json:"tempC"`
	SetpointC  float64 `json:"setpointC"`
	MaxTempC   float64 `json:"maxTempC"`
	DutyPct    float64 `json:"dutyPct"`
	ManualDuty float64 `json:"manualDuty"`
	PowerW     float64 `json:"powerW"`
	SSROn      bool    `json:"ssrOn"`
	OverTemp   bool    `json:"overTemp"`
}

// PlantState 汇总全部被控对象与安全联锁状态。
type PlantState struct {
	EStop       bool       `json:"estop"`
	CurtainTrip bool       `json:"curtainTrip"`
	ModeAuto    bool       `json:"modeAuto"`
	SlotPhoto   bool       `json:"slotPhoto"`
	LimitSwitch bool       `json:"limitSwitch"`
	OrangeBtn   bool       `json:"orangeBtn"`
	LampPwr     bool       `json:"lampPwr"`
	LampRun     bool       `json:"lampRun"`
	LampWarn    bool       `json:"lampWarn"`
	LampAlm     bool       `json:"lampAlm"`
	Buzzer      bool       `json:"buzzer"`
	Servo       ServoState `json:"servo"`
	Vfd         VfdState   `json:"vfd"`
	Tank        TankState  `json:"tank"`
	Weigh       WeighState `json:"weigh"`
	Heat        HeatState  `json:"heat"`
	Alarms      []string   `json:"alarms"`
}

// RegisterEntry 是一条按当前品牌档案投影后的监视表条目。
type RegisterEntry struct {
	Addr   string `json:"addr"`
	Group  string `json:"group"`
	TagID  string `json:"tagId,omitempty"`
	Label  string `json:"label,omitempty"`
	Type   string `json:"type"` // bool | int | float
	Dir    string `json:"dir"`
	Value  any    `json:"value"`
	Forced bool   `json:"forced"`
}

// SensorModeParams 配置 random / cycle 数据发生器参数。
type SensorModeParams struct {
	Min       float64 `json:"min"`
	Max       float64 `json:"max"`
	PeriodSec float64 `json:"periodSec,omitempty"`
	Wave      string  `json:"wave,omitempty"` // sine | triangle | square
}

// SensorDef 定义一个智能或工控传感器的运行时状态。
type SensorDef struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Category     string           `json:"category"` // env | mech | det | industrial
	Kind         string           `json:"kind"`     // analog | bool
	Unit         string           `json:"unit"`
	ModelFile    string           `json:"modelFile,omitempty"`
	ShowcaseNode string           `json:"showcaseNode,omitempty"`
	LinkTagID    string           `json:"linkTagId,omitempty"`  // 工控开关量关联语义 TagID
	PLCAddr      string           `json:"plcAddr,omitempty"`    // mapped 模式 PLC 地址（留空=未绑定）
	DirectAddr   string           `json:"directAddr,omitempty"` // direct 模式 PLC 地址（可选）
	ModbusAddr   string           `json:"modbusAddr,omitempty"` // Modbus TCP 地址（可选）
	PLCDir       string           `json:"plcDir,omitempty"`     // "in"(传感器→PLC, 默认) | "out"(PLC→传感器)
	Value        any              `json:"value"`
	Mode         string           `json:"mode"` // fixed | random | cycle
	Params       SensorModeParams `json:"params"`
	AlarmHigh    *float64         `json:"alarmHigh,omitempty"`
	AlarmLow     *float64         `json:"alarmLow,omitempty"`
	Alarm        bool             `json:"alarm"`
	Enabled      bool             `json:"enabled"`
}

// EffectivePLCAddr 根据 feedbackMode 返回传感器当前生效的 PLC 地址（空串表示未绑定）。
func (s SensorDef) EffectivePLCAddr(feedbackMode string) string {
	dir := s.PLCDir
	if dir == "" {
		dir = "in"
	}
	if feedbackMode == "direct" && dir == "in" && s.DirectAddr != "" {
		return s.DirectAddr
	}
	return s.PLCAddr
}

// TagAddrPatch 描述用户手动覆盖的单个语义点位 PLC 地址（仅会话内存/localStorage，不落盘）。
type TagAddrPatch struct {
	Addr       *string `json:"addr,omitempty"`
	DirectAddr *string `json:"directAddr,omitempty"`
	ModbusAddr *string `json:"modbusAddr,omitempty"`
}

// SensorBindingPatch 描述用户手动覆盖的单个传感器 PLC 地址/方向映射（仅会话内存/localStorage）。
type SensorBindingPatch struct {
	PLCAddr    *string `json:"plcAddr,omitempty"`
	DirectAddr *string `json:"directAddr,omitempty"`
	ModbusAddr *string `json:"modbusAddr,omitempty"`
	PLCDir     *string `json:"plcDir,omitempty"` // "in" | "out"
}

// SensorTemplate 是可导入/导出的拓扑模板。
type SensorTemplate struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Sensors     []SensorTemplateRow `json:"sensors"`
}

type SensorTemplateRow struct {
	ID      string           `json:"id"`
	Enabled bool             `json:"enabled"`
	Mode    string           `json:"mode"`
	Value   any              `json:"value,omitempty"`
	Params  SensorModeParams `json:"params"`
}

// OperationLog 记录一次仿真操作或外部 TCP 写入事件。
type OperationLog struct {
	ID        int64  `json:"id"`
	TS        int64  `json:"ts"`
	Source    string `json:"source"` // ui | tcp | plc | system
	Action    string `json:"action"`
	Target    string `json:"target"`
	Detail    string `json:"detail"`
	Severity  string `json:"severity"` // info | warn | alarm
}

// StateSnapshot 是 /api/sim-ws 向前端推送的唯一统一状态快照（虚拟/真机 0 分支）。
type StateSnapshot struct {
	SessionID      string           `json:"sessionId"`
	TS             int64            `json:"ts"`
	Status         ControllerStatus `json:"status"`
	Profile        IOProfile        `json:"profile"`
	EnabledModules map[string]bool  `json:"enabledModules"`
	Tags           map[string]any   `json:"tags"`
	Forced         map[string]bool  `json:"forced"`
	Registers      []RegisterEntry  `json:"registers"`
	Plant          PlantState       `json:"plant"`
	Sensors        []SensorDef      `json:"sensors"`
	Logs           []OperationLog   `json:"logs"`
}
