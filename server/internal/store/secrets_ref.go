package store

import (
	"encoding/json"
	"strings"
)

// SecretForRef 按服务商代理的 keyRef 从密钥表取凭据：
//
//	provider:<id>  → chatProviderKeys 里该提供商的 Key
//	setting:<name> → 密钥表里的同名键（搜索等平铺密钥）
//
// 返回空串表示没配；调用方仍可使用请求体里的 inline key（APK 的密钥在 Keystore、
// 设置页测试按钮的草稿 Key 还没落盘，这两类场景服务端读不到）。
func (s *Store) SecretForRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	values, err := s.Load()
	if err != nil {
		return ""
	}
	var secrets map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(values[SecretsKey])), &secrets) != nil {
		return ""
	}
	switch {
	case strings.HasPrefix(ref, "provider:"):
		id := strings.TrimSpace(strings.TrimPrefix(ref, "provider:"))
		if id == "" {
			return ""
		}
		return providerKeyFrom(secrets["chatProviderKeys"], id)
	case strings.HasPrefix(ref, "setting:"):
		return secretText(secrets[strings.TrimPrefix(ref, "setting:")])
	default:
		return ""
	}
}

// providerKeyFrom 兼容 chatProviderKeys 的两种历史形态：当前落盘是 JSON 串，
// 更早的版本可能直接是对象。只读不写，形状不对就返回空。
func providerKeyFrom(raw any, id string) string {
	switch value := raw.(type) {
	case string:
		var keys map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(value)), &keys) != nil {
			return ""
		}
		return secretText(keys[id])
	case map[string]any:
		return secretText(value[id])
	default:
		return ""
	}
}

// ClearSecretRefs 把页面显式报空的 keyRef 从磁盘密钥表里删掉。
// overlay 只活在内存：只删覆盖层的话，进程重启后 resolver 回落磁盘，已删除的 Key 复活；
// APK 端的回填（读磁盘表补 Keystore）也会把刚删的 Key 原样写回去。
// 表里本来没有对应条目时是空操作；表解析失败不当错误 —— 没有可清的东西，别打断同步。
// 整段持有写锁：Load 与落盘之间若插进另一个 SecretsKey 写者（保存设置 / 并发写密钥），
// 整键替换会把它的写入回滚。写锁内直接改缓存再 saveLocked，与 MergeAndSave 同路径但不留窗口。
func (s *Store) ClearSecretRefs(refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	values, err := s.loadLocked()
	if err != nil {
		return err
	}
	raw := strings.TrimSpace(values[SecretsKey])
	if raw == "" {
		return nil
	}
	var secrets map[string]any
	if json.Unmarshal([]byte(raw), &secrets) != nil || secrets == nil {
		return nil
	}
	changed := false
	for _, ref := range refs {
		switch {
		case strings.HasPrefix(ref, "setting:"):
			name := strings.TrimPrefix(ref, "setting:")
			if name == "" {
				continue
			}
			if _, exists := secrets[name]; exists {
				delete(secrets, name)
				changed = true
			}
		case strings.HasPrefix(ref, "provider:"):
			id := strings.TrimPrefix(ref, "provider:")
			if id == "" {
				continue
			}
			if removeProviderKey(secrets, id) {
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	blob, err := marshalCompact(secrets)
	if err != nil {
		return err
	}
	text := string(blob)
	s.mu.Lock()
	s.cache[SecretsKey] = text
	s.mu.Unlock()
	// 只改密钥表，会话没有变化：不合并（合并会顺带把磁盘上的会话重写一遍）。
	return s.saveLocked(false)
}

// removeProviderKey 从 chatProviderKeys 里删掉一个提供商的 Key，两种历史形态都认。
// 删完为空时保留空对象（清掉整个键会让下次解析找不到形状）。
func removeProviderKey(secrets map[string]any, id string) bool {
	raw, exists := secrets["chatProviderKeys"]
	if !exists {
		return false
	}
	switch value := raw.(type) {
	case string:
		var keys map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(value)), &keys) != nil || keys == nil {
			return false
		}
		if _, hit := keys[id]; !hit {
			return false
		}
		delete(keys, id)
		blob, err := marshalCompact(keys)
		if err != nil {
			return false
		}
		secrets["chatProviderKeys"] = string(blob)
		return true
	case map[string]any:
		if _, hit := value[id]; !hit {
			return false
		}
		delete(value, id)
		return true
	default:
		return false
	}
}

func secretText(raw any) string {
	if text, ok := raw.(string); ok {
		return strings.TrimSpace(text)
	}
	return ""
}
