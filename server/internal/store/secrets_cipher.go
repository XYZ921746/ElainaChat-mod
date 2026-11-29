package store

// 密钥表回迁：把 main/secrets.enc 读回明文。
//
// 为什么不再单独加密落盘：加密文件的解密依赖「当前用户 + 本机」（DPAPI），换机器、换账户或
// 文件损坏都会解不开；而「解不开」与「没有密钥表」在读取层无法区分，一旦被当成后者，
// 下一次保存就会把空表写回去，用户全部 Key 静默丢失且不可恢复。
// 密钥表因此与其它键一起留在 main/store.json，加密不再带来净收益。
//
// 本文件只保留「把旧密文读出来」的能力，供启动时一次性回迁；不再写任何密文。

import (
	"os"
	"strings"
)

// secretsCipherFile 是旧版加密密钥表的文件名（与 main/store.json 同目录）。
const secretsCipherFile = "secrets.enc"

// SecretsCipherFileName 暴露文件名给启动日志（只写相对位置，不暴露完整路径）。
func SecretsCipherFileName() string { return secretsCipherFile }

// SecretsCipherAvailable 表示当前平台能不能解开旧密文（回迁的前提）。
func SecretsCipherAvailable() bool { return platformCipherAvailable() }

// SecretsCipherBackend 是后端名，用于日志与诊断（"dpapi" / "none"）。
func SecretsCipherBackend() string { return platformCipherName() }

// MigrateCipherToPlaintext 把旧版加密落盘的密钥表读回明文，写进 main/store.json，
// 成功后才删除 secrets.enc。幂等：没有密文文件时是空操作。
//
// 顺序必须是「先写明文、再删密文」：反过来时写失败就等于密钥表被删掉。
// 解不开时**不删文件**：那台机器上的 Key 仍可能从文件本身或备份里找回，
// 替用户做不可逆的决定比留一个解不开的文件更糟。
func (s *Store) MigrateCipherToPlaintext() (bool, error) {
	raw, err := os.ReadFile(s.secretsFile)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if len(raw) == 0 {
		// 空文件没有可搬的内容：直接删掉，免得每次启动都重试。
		return s.removeCipherFile()
	}
	plain, err := decryptSecrets(raw)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(plain) == "" {
		return s.removeCipherFile()
	}
	// store.json 里已有非空明文时以它为准：那可能是用户在旧版之后重新填的，比密文新。
	legacy, ok := s.readStoreFile()
	if ok && strings.TrimSpace(legacy[SecretsKey]) != "" {
		return s.removeCipherFile()
	}
	if legacy == nil {
		legacy = map[string]string{}
	}
	legacy[SecretsKey] = plain
	if err := s.writeJSONAtomic(s.storeFile, legacy); err != nil {
		return false, err
	}
	s.Invalidate()
	return s.removeCipherFile()
}

// removeCipherFile 删掉旧密文文件；本来就没有时不算错误。
func (s *Store) removeCipherFile() (bool, error) {
	if err := os.Remove(s.secretsFile); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// decryptSecrets 解出密钥表明文。data 为空表示没有可解的内容。
func decryptSecrets(data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	if !platformCipherAvailable() {
		return "", errCipherUnavailable
	}
	raw, err := platformDecrypt(data)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// cipherError 用错误值而不是字符串比较，调用方据此区分
// 「解不开（凭据换了 / 文件坏了）」与「这台机器压根不支持」。
type cipherError struct{ msg string }

func (e *cipherError) Error() string { return e.msg }

var errCipherUnavailable = &cipherError{msg: "当前平台没有可用的系统凭据加密后端"}
