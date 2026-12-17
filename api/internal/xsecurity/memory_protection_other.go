//go:build !linux

package xsecurity

// DisableMemoryDump 在非 Linux 平台（如本地 macOS 开发）上为空操作。
// 生产环境是 Linux，实际实现见 memory_protection.go。
func DisableMemoryDump() {}
