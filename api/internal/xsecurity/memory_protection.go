//go:build linux

package xsecurity

import "syscall"

// DisableMemoryDump 禁用内存转储，降低敏感数据泄露风险
func DisableMemoryDump() {
	syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 0, Max: 0})
	syscall.RawSyscall(syscall.SYS_PRCTL, 4, 0, 0)
}
