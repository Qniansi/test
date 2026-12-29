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

// SLMP3E 实现三菱 MC 协议 3E 二进制帧 TCP 驱动（支持 FX5U / iQ-F / iQ-R / Q / L 系列）。
type SLMP3E struct {
	mu      sync.Mutex
	conn    net.Conn
	cfg     Config
	timeout time.Duration
}

func NewSLMP3E() *SLMP3E {
	return &SLMP3E{timeout: 1000 * time.Millisecond}
}

func (s *SLMP3E) Protocol() string { return "slmp3e" }

func (s *SLMP3E) Connect(ctx context.Context, cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
	port := cfg.Port
	if port <= 0 {
		port = 5007
	}
	timeout := time.Duration(cfg.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 1000 * time.Millisecond
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("连接三菱 SLMP 3E (%s) 失败: %w", addr, err)
	}
	s.conn = conn
	s.cfg = cfg
	s.cfg.Port = port
	s.timeout = timeout
	return nil
}

func (s *SLMP3E) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		err := s.conn.Close()
		s.conn = nil
		return err
	}
	return nil
}

func (s *SLMP3E) Ping(ctx context.Context) error {
	_, err := s.BatchRead(ctx, []TagSpec{{ID: "_ping", Addr: "M0", Type: "bool"}})
	return err
}

func (s *SLMP3E) exchange(payload []byte) ([]byte, error) {
	if s.conn == nil {
		return nil, fmt.Errorf("SLMP 3E 尚未连接")
	}
	// 3E 二进制帧头：50 00 00 FF FF 03 00 + dataLen(2) + timer(2) + payload
	dataLen := uint16(2 + len(payload))
	frame := make([]byte, 11+len(payload))
	frame[0] = 0x50
	frame[1] = 0x00
	frame[2] = 0x00
	frame[3] = 0xFF
	frame[4] = 0xFF
	frame[5] = 0x03
	frame[6] = 0x00
	binary.LittleEndian.PutUint16(frame[7:9], dataLen)
	binary.LittleEndian.PutUint16(frame[9:11], 0x0010) // 监控定时器 4s
	copy(frame[11:], payload)

	_ = s.conn.SetDeadline(time.Now().Add(s.timeout))
	if _, err := s.conn.Write(frame); err != nil {
		return nil, fmt.Errorf("SLMP 发送失败: %w", err)
	}

	hdr := make([]byte, 9)
	if _, err := io.ReadFull(s.conn, hdr); err != nil {
		return nil, fmt.Errorf("SLMP 读取响应头失败: %w", err)
	}
	if hdr[0] != 0xD0 || hdr[1] != 0x00 {
		return nil, fmt.Errorf("SLMP 响应副标题异常: %02X %02X", hdr[0], hdr[1])
	}
	respLen := int(binary.LittleEndian.Uint16(hdr[7:9]))
	if respLen < 2 {
		return nil, fmt.Errorf("SLMP 响应长度异常: %d", respLen)
	}
	body := make([]byte, respLen)
	if _, err := io.ReadFull(s.conn, body); err != nil {
		return nil, fmt.Errorf("SLMP 读取响应体失败: %w", err)
	}
	endCode := binary.LittleEndian.Uint16(body[0:2])
	if endCode != 0 {
		return nil, fmt.Errorf("三菱 PLC 返回 SLMP 错误码: 0x%04X", endCode)
	}
	return body[2:], nil
}

func encodeDevAddr(dev address.MitsuAddr, count uint16, cmd, sub uint16, extra []byte) []byte {
	p := make([]byte, 10+len(extra))
	binary.LittleEndian.PutUint16(p[0:2], cmd)
	binary.LittleEndian.PutUint16(p[2:4], sub)
	p[4] = byte(dev.Index & 0xFF)
	p[5] = byte((dev.Index >> 8) & 0xFF)
	p[6] = byte((dev.Index >> 16) & 0xFF)
	p[7] = dev.Code
	binary.LittleEndian.PutUint16(p[8:10], count)
	copy(p[10:], extra)
	return p
}

func (s *SLMP3E) readBits(dev address.MitsuAddr, count uint16) ([]bool, error) {
	data, err := s.exchange(encodeDevAddr(dev, count, 0x0401, 0x0001, nil))
	if err != nil {
		return nil, err
	}
	needBytes := (int(count) + 1) / 2
	if len(data) < needBytes {
		return nil, fmt.Errorf("SLMP 读位返回长度不足: got %d need %d", len(data), needBytes)
	}
	res := make([]bool, count)
	for i := 0; i < int(count); i++ {
		b := data[i/2]
		if i%2 == 0 {
			res[i] = (b & 0x10) != 0
		} else {
			res[i] = (b & 0x01) != 0
		}
	}
	return res, nil
}

func (s *SLMP3E) readWords(dev address.MitsuAddr, count uint16) ([]uint16, error) {
	data, err := s.exchange(encodeDevAddr(dev, count, 0x0401, 0x0000, nil))
	if err != nil {
		return nil, err
	}
	if len(data) < int(count)*2 {
		return nil, fmt.Errorf("SLMP 读字返回长度不足: got %d need %d", len(data), int(count)*2)
	}
	res := make([]uint16, count)
	for i := 0; i < int(count); i++ {
		res[i] = binary.LittleEndian.Uint16(data[i*2 : i*2+2])
	}
	return res, nil
}

func (s *SLMP3E) BatchRead(ctx context.Context, tags []TagSpec) (map[string]any, error) {
	_ = ctx
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]any, len(tags))

	// 简单按软元件前缀分组并合并连续区间读取（单组跨度 ≤ 128）。
	type parsedTag struct {
		tag TagSpec
		dev address.MitsuAddr
	}
	bitGroups := map[string][]parsedTag{}
	wordGroups := map[string][]parsedTag{}
	for _, t := range tags {
		dev, err := address.ParseMitsubishi(t.Addr)
		if err != nil {
			return nil, err
		}
		if t.Type == "bool" || dev.Kind == address.KindBit {
			bitGroups[dev.Prefix] = append(bitGroups[dev.Prefix], parsedTag{t, dev})
		} else {
			wordGroups[dev.Prefix] = append(wordGroups[dev.Prefix], parsedTag{t, dev})
		}
	}

	for _, group := range bitGroups {
		minIdx, maxIdx := group[0].dev.Index, group[0].dev.Index
		for _, g := range group[1:] {
			if g.dev.Index < minIdx {
				minIdx = g.dev.Index
			}
			if g.dev.Index > maxIdx {
				maxIdx = g.dev.Index
			}
		}
		if maxIdx-minIdx < 256 {
			start := group[0].dev
			start.Index = minIdx
			bits, err := s.readBits(start, uint16(maxIdx-minIdx+1))
			if err != nil {
				return nil, err
			}
			for _, g := range group {
				out[g.tag.ID] = bits[g.dev.Index-minIdx]
			}
		} else {
			for _, g := range group {
				bits, err := s.readBits(g.dev, 1)
				if err != nil {
					return nil, err
				}
				out[g.tag.ID] = bits[0]
			}
		}
	}

	for _, group := range wordGroups {
		minIdx, maxEnd := group[0].dev.Index, group[0].dev.Index+wordLen(group[0].tag.Type)
		for _, g := range group[1:] {
			end := g.dev.Index + wordLen(g.tag.Type)
			if g.dev.Index < minIdx {
				minIdx = g.dev.Index
			}
			if end > maxEnd {
				maxEnd = end
			}
		}
		if maxEnd-minIdx <= 128 {
			start := group[0].dev
			start.Index = minIdx
			words, err := s.readWords(start, uint16(maxEnd-minIdx))
			if err != nil {
				return nil, err
			}
			for _, g := range group {
				off := g.dev.Index - minIdx
				out[g.tag.ID] = decodeWords(words[off:], g.tag.Type)
			}
		} else {
			for _, g := range group {
				words, err := s.readWords(g.dev, uint16(wordLen(g.tag.Type)))
				if err != nil {
					return nil, err
				}
				out[g.tag.ID] = decodeWords(words, g.tag.Type)
			}
		}
	}
	return out, nil
}

func (s *SLMP3E) BatchWrite(ctx context.Context, writes []WriteOp) error {
	_ = ctx
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range writes {
		dev, err := address.ParseMitsubishi(w.Addr)
		if err != nil {
			return err
		}
		switch w.Type {
		case "bool":
			b := byte(0x00)
			if toBool(w.Value) {
				b = 0x10
			}
			if _, err := s.exchange(encodeDevAddr(dev, 1, 0x1401, 0x0001, []byte{b})); err != nil {
				return err
			}
		case "float":
			bits := math.Float32bits(float32(toFloat(w.Value)))
			buf := make([]byte, 4)
			binary.LittleEndian.PutUint32(buf, bits)
			if _, err := s.exchange(encodeDevAddr(dev, 2, 0x1401, 0x0000, buf)); err != nil {
				return err
			}
		default: // int16 / int32
			iv := int64(math.Round(toFloat(w.Value)))
			buf := make([]byte, 2)
			binary.LittleEndian.PutUint16(buf, uint16(int16(iv)))
			if _, err := s.exchange(encodeDevAddr(dev, 1, 0x1401, 0x0000, buf)); err != nil {
				return err
			}
		}
	}
	return nil
}

func wordLen(t string) uint32 {
	if t == "float" {
		return 2
	}
	return 1
}

func decodeWords(words []uint16, t string) any {
	if t == "float" && len(words) >= 2 {
		u := uint32(words[0]) | (uint32(words[1]) << 16)
		return float64(math.Float32frombits(u))
	}
	if len(words) >= 1 {
		return int(int16(words[0]))
	}
	return 0
}

func toBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	default:
		return false
	}
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case float32:
		return float64(x)
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case uint16:
		return float64(x)
	case bool:
		if x {
			return 1
		}
		return 0
	default:
		return 0
	}
}
