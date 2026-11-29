//go:build !windows

package store

// 非 Windows 桌面（Linux / macOS 从源码运行）：没有系统凭据加密后端。
// 不假装加密：密钥表继续留在 main/store.json（明文），启动时由调用方打一条告警。
// 要出 Linux 发行包时应在这里接 libsecret（Secret Service API），结构不需要改。

func platformCipherAvailable() bool { return false }

func platformCipherName() string { return "none" }

func platformEncrypt([]byte) ([]byte, error) { return nil, nil }

func platformDecrypt([]byte) ([]byte, error) { return nil, errCipherUnavailable }
