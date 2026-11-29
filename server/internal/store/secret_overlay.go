package store

import (
	"encoding/json"
	"strings"
	"sync"
)

// SecretOverlay 是「只活在内存里」的密钥覆盖层：APK 的 Key 存在 Android Keystore，
// 服务端读不到；页面启动后把 Key 同步过来放这里，服务商代理就能按 keyRef 取值，
// 请求体里不再需要携带 Key。进程退出即消失 —— Keystore 仍是静态权威，
// 服务端只持会话期副本，不落盘、不进备份。
type SecretOverlay struct {
	mu     sync.RWMutex
	values map[string]string
}

func NewSecretOverlay() *SecretOverlay {
	return &SecretOverlay{values: map[string]string{}}
}

// Set 覆盖一条（ref 形如 provider:<id> / setting:<name>）。空值 = 取消覆盖，回落磁盘。
func (o *SecretOverlay) Set(ref, value string) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if text := strings.TrimSpace(value); text != "" {
		o.values[ref] = text
		return
	}
	delete(o.values, ref)
}

// Get 取一条；没有返回空串。
func (o *SecretOverlay) Get(ref string) string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.values[strings.TrimSpace(ref)]
}

// Lookup 额外告诉调用方「这条 ref 是否被页面同步过」：墓碑条目（页面显式报空的 ref）
// 返回 ("", true)，调用方必须据此停止磁盘回落 —— 否则已删除的 Key 会从磁盘旧值里复活。
// 与 Set 的空值语义不同：Set 空值是「取消覆盖」，Replace 快照里的空值是「用户删了它」。
func (o *SecretOverlay) Lookup(ref string) (string, bool) {
	o.mu.RLock()
	defer o.mu.RUnlock()
	value, ok := o.values[strings.TrimSpace(ref)]
	return value, ok
}

// Tombstone 记一条「页面显式清空」的墓碑：覆盖层保留空值，resolver 据此停止磁盘回落。
// 与 Set(ref, "") 的区别是 Set 空值表示取消覆盖（回落磁盘），这里表示真的删了。
func (o *SecretOverlay) Tombstone(ref string) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.values[ref] = ""
}

// Snapshot 返回当前覆盖层（含显式清空的墓碑，值为 ""）。
// 只给状态查询用：页面只需要知道哪些 ref 有凭据，不需要值本身。
func (o *SecretOverlay) Snapshot() map[string]string {
	o.mu.RLock()
	defer o.mu.RUnlock()
	out := make(map[string]string, len(o.values))
	for ref, value := range o.values {
		out[ref] = value
	}
	return out
}

// Count 是当前覆盖的条目数（供状态展示与测试）；墓碑不算 —— 它没有凭据。
func (o *SecretOverlay) Count() int {
	o.mu.RLock()
	defer o.mu.RUnlock()
	count := 0
	for _, value := range o.values {
		if value != "" {
			count++
		}
	}
	return count
}

// Replace 用一批整体替换（页面每次同步都发全量快照，避免残留旧 Key）。
// 空值条目按墓碑保留：它是页面「显式清空」的意思，必须挡住磁盘回落。
func (o *SecretOverlay) Replace(values map[string]string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	next := make(map[string]string, len(values))
	for ref, value := range values {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		next[ref] = strings.TrimSpace(value)
	}
	o.values = next
	count := 0
	for _, value := range next {
		if value != "" {
			count++
		}
	}
	return count
}

// SecretResolver 组合「内存覆盖层 → 服务端密钥表」：页面同步过的条目（含显式清空的墓碑）
// 以页面为准，其余按 keyRef 从磁盘密钥表读（Web 端与未同步的条目）。
// 只在覆盖层「缺位」时才回落磁盘 —— 缺位与墓碑是两回事，混着就会让已删 Key 复活。
func (s *Store) SecretResolver(overlay *SecretOverlay) func(ref string) string {
	return func(ref string) string {
		if overlay != nil {
			if value, synced := overlay.Lookup(ref); synced {
				return value
			}
		}
		return s.SecretForRef(ref)
	}
}

// ParseSecretRefs 把页面发来的「API_SECRET_NAMES 形状」翻成 keyRef 表：
// chatProviderKeys（对象或 JSON 串）→ provider:<id>；其余平铺名字 → setting:<name>。
// 空值原样保留为 "" 条目：页面发的是全量快照，空值是显式清空，不是"没提"。
func ParseSecretRefs(raw map[string]any) map[string]string {
	out := map[string]string{}
	for name, value := range raw {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if name == "chatProviderKeys" {
			switch v := value.(type) {
			case string:
				var keys map[string]string
				if json.Unmarshal([]byte(strings.TrimSpace(v)), &keys) == nil {
					for id, key := range keys {
						out["provider:"+strings.TrimSpace(id)] = strings.TrimSpace(key)
					}
				}
			case map[string]any:
				for id, key := range v {
					if text, ok := key.(string); ok {
						out["provider:"+strings.TrimSpace(id)] = strings.TrimSpace(text)
					}
				}
			}
			continue
		}
		if text, ok := value.(string); ok {
			out["setting:"+name] = strings.TrimSpace(text)
		}
	}
	for ref := range out {
		if ref == "provider:" || ref == "setting:" {
			delete(out, ref)
		}
	}
	return out
}
