package driver

import "context"

// Config 定义 PLC 连接参数（供所有品牌驱动共用）。
type Config struct {
	Protocol   string `json:"protocol"`             // "slmp3e" | "modbus-tcp" | "modbus-rtu" | 未来 "s7-1200" 等
	Host       string `json:"host"`                 // PLC IP 或主机名
	Port       int    `json:"port"`                 // TCP 端口（SLMP 默认 5007，Modbus TCP 默认 502）
	UnitID     byte   `json:"unitId,omitempty"`     // Modbus 从站站号（默认 1）
	TimeoutMs  int    `json:"timeoutMs,omitempty"`  // 超时毫秒（默认 1000）
	SerialPort string `json:"serialPort,omitempty"` // RTU 预留
	BaudRate   int    `json:"baudRate,omitempty"`   // RTU 预留
	Parity     string `json:"parity,omitempty"`     // RTU 预留
}

// TagSpec 描述一个待读写的语义点位与地址映射。
type TagSpec struct {
	ID         string `json:"id"`
	Addr       string `json:"addr"`
	ModbusAddr string `json:"modbusAddr,omitempty"`
	Type       string `json:"type"` // "bool" | "int" | "float"
}

// WriteOp 描述一次写入操作。
type WriteOp struct {
	ID         string `json:"id"`
	Addr       string `json:"addr"`
	ModbusAddr string `json:"modbusAddr,omitempty"`
	Type       string `json:"type"`
	Value      any    `json:"value"`
}

// PLCDriver 是真实 PLC 协议驱动的统一插件接口。
// 后续接入西门子 S7、欧姆龙 FINS 等仅需实现此接口并调用 RegisterDriver 注册。
type PLCDriver interface {
	Protocol() string
	Connect(ctx context.Context, cfg Config) error
	Close() error
	BatchRead(ctx context.Context, tags []TagSpec) (map[string]any, error)
	BatchWrite(ctx context.Context, writes []WriteOp) error
	Ping(ctx context.Context) error
}
