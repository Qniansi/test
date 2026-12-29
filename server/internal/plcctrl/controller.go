package plcctrl

import (
	"context"

	"plc-sim-platform/server/internal/model"
)

// PLCController 是虚拟 PLC 与真实 PLC 的唯一抽象契约。
// 无论底层是 virtual / slmp3e / modbus-tcp / bridge-relay 还是未来 S7，
// 下游 PlantEngine 与前端 WebSocket 均走完全同一条流水线。
type PLCController interface {
	Mode() string
	Connect(ctx context.Context, cfg model.ControllerConfig, profile model.IOProfile) error
	Close() error
	ReadOutputs(ctx context.Context) (map[string]any, error)
	WriteInputs(ctx context.Context, inputs map[string]any) error
	WriteOutput(tagID string, val any) error
	ForceTag(tagID string, val any, locked bool) error
	SetPreset(preset string) error
	ApplyProfile(profile model.IOProfile, feedbackMode string)
	SetActiveTags(active map[string]bool) // nil=全部允许(兼容单测)，非 nil=仅读写 active[id]==true
	SetFeedbackEnabled(enabled bool)
	Status() model.ControllerStatus
	BuildRegisters(profile model.IOProfile, plant model.PlantState) []model.RegisterEntry
	SnapshotTags() (map[string]any, map[string]bool)
}
