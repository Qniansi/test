package driver

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"sync"
	"time"

	"plc-sim-platform/bridge/pkg/address"
)

// ModbusTCP 实现标准 Modbus TCP 客户端（功能码 0x01/0x02/0x03/0x04/0x05/0x06/0x10）。
type ModbusTCP struct {
	mu      sync.Mutex
	conn    net.Conn
	cfg     Config
	txID    uint16
	unitID  byte
	timeout time.Duration
}

func NewModbusTCP() *ModbusTCP {
	return &ModbusTCP{unitID: 1, timeout: 1000 * time.Millisecond}
}

func (m *ModbusTCP) Protocol() string { return "modbus-tcp" }

func (m *ModbusTCP) Connect(ctx context.Context, cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil {
		_ = m.conn.Close()
		m.conn = nil
	}
	port := cfg.Port
	if port <= 0 {
		port = 502
	}
	timeout := time.Duration(cfg.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 1000 * time.Millisecond
	}
	unitID := cfg.UnitID
	if unitID == 0 {
		unitID = 1
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("连接 Modbus TCP (%s) 失败: %w", addr, err)
	}
	m.conn = conn
	m.cfg = cfg
	m.cfg.Port = port
	m.unitID = unitID
	m.timeout = timeout
	return nil
}

func (m *ModbusTCP) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil {
		err := m.conn.Close()
		m.conn = nil
		return err
	}
	return nil
}

func (m *ModbusTCP) Ping(ctx context.Context) error {
	_, err := m.BatchRead(ctx, []TagSpec{{ID: "_ping", Addr: "40001", ModbusAddr: "40001", Type: "int"}})
	return err
}

func (m *ModbusTCP) exchange(fc byte, pduData []byte) ([]byte, error) {
	if m.conn == nil {
		return nil, fmt.Errorf("Modbus TCP 尚未连接")
	}
	m.txID++
	frame := make([]byte, 8+len(pduData))
	binary.BigEndian.PutUint16(frame[0:2], m.txID)
	binary.BigEndian.PutUint16(frame[2:4], 0)
	binary.BigEndian.PutUint16(frame[4:6], uint16(2+len(pduData)))
	frame[6] = m.unitID
	frame[7] = fc
	copy(frame[8:], pduData)

	_ = m.conn.SetDeadline(time.Now().Add(m.timeout))
	if _, err := m.conn.Write(frame); err != nil {
		return nil, fmt.Errorf("Modbus TCP 发送失败: %w", err)
	}
	hdr := make([]byte, 7)
	if _, err := io.ReadFull(m.conn, hdr); err != nil {
		return nil, fmt.Errorf("Modbus TCP 读响应头失败: %w", err)
	}
	remLen := int(binary.BigEndian.Uint16(hdr[4:6])) - 1
	if remLen < 1 {
		return nil, fmt.Errorf("Modbus TCP 响应长度异常: %d", remLen)
	}
	pdu := make([]byte, remLen)
	if _, err := io.ReadFull(m.conn, pdu); err != nil {
		return nil, fmt.Errorf("Modbus TCP 读响应体失败: %w", err)
	}
	if pdu[0] == (fc | 0x80) {
		code := byte(0)
		if len(pdu) > 1 {
			code = pdu[1]
		}
		return nil, fmt.Errorf("Modbus 异常响应 fc=0x%02X code=0x%02X", fc, code)
	}
	return pdu[1:], nil
}

func resolveModbus(addr, mbAddr string) (address.ModbusAddr, error) {
	if mbAddr != "" {
		return address.ParseModbus(mbAddr)
	}
	return address.ParseModbus(addr)
}

func (m *ModbusTCP) BatchRead(ctx context.Context, tags []TagSpec) (map[string]any, error) {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]any, len(tags))
	for _, t := range tags {
		ma, err := resolveModbus(t.Addr, t.ModbusAddr)
		if err != nil {
			return nil, err
		}
		pdu := make([]byte, 4)
		binary.BigEndian.PutUint16(pdu[0:2], ma.Offset)
		switch ma.Area {
		case address.ModbusCoil, address.ModbusDiscreteInput:
			fc := byte(0x01)
			if ma.Area == address.ModbusDiscreteInput {
				fc = 0x02
			}
			binary.BigEndian.PutUint16(pdu[2:4], 1)
			data, err := m.exchange(fc, pdu)
			if err != nil || len(data) < 2 {
				return nil, fmt.Errorf("读取 Modbus 位 %s 失败: %v", ma.Raw, err)
			}
			out[t.ID] = (data[1] & 0x01) != 0
		case address.ModbusHoldingReg, address.ModbusInputRegister:
			fc := byte(0x03)
			if ma.Area == address.ModbusInputRegister {
				fc = 0x04
			}
			cnt := uint16(1)
			if t.Type == "float" {
				cnt = 2
			}
			binary.BigEndian.PutUint16(pdu[2:4], cnt)
			data, err := m.exchange(fc, pdu)
			if err != nil || len(data) < 1+int(cnt)*2 {
				return nil, fmt.Errorf("读取 Modbus 寄存器 %s 失败: %v", ma.Raw, err)
			}
			if t.Type == "float" {
				u := binary.BigEndian.Uint32(data[1:5])
				out[t.ID] = float64(math.Float32frombits(u))
			} else {
				out[t.ID] = int(int16(binary.BigEndian.Uint16(data[1:3])))
			}
		}
	}
	return out, nil
}

func (m *ModbusTCP) BatchWrite(ctx context.Context, writes []WriteOp) error {
	_ = ctx
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range writes {
		ma, err := resolveModbus(w.Addr, w.ModbusAddr)
		if err != nil {
			return err
		}
		if w.Type == "bool" || ma.Area == address.ModbusCoil {
			pdu := make([]byte, 4)
			binary.BigEndian.PutUint16(pdu[0:2], ma.Offset)
			if toBool(w.Value) {
				binary.BigEndian.PutUint16(pdu[2:4], 0xFF00)
			}
			if _, err := m.exchange(0x05, pdu); err != nil {
				return err
			}
		} else if w.Type == "float" {
			pdu := make([]byte, 9)
			binary.BigEndian.PutUint16(pdu[0:2], ma.Offset)
			binary.BigEndian.PutUint16(pdu[2:4], 2)
			pdu[4] = 4
			binary.BigEndian.PutUint32(pdu[5:9], math.Float32bits(float32(toFloat(w.Value))))
			if _, err := m.exchange(0x10, pdu); err != nil {
				return err
			}
		} else {
			pdu := make([]byte, 4)
			binary.BigEndian.PutUint16(pdu[0:2], ma.Offset)
			binary.BigEndian.PutUint16(pdu[2:4], uint16(int16(math.Round(toFloat(w.Value)))))
			if _, err := m.exchange(0x06, pdu); err != nil {
				return err
			}
		}
	}
	return nil
}
