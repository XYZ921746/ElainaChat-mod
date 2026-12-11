package external

import (
	"encoding/json"
	"strings"
)

// 外部接口的凭据怎么存。
//
// 每个实例的凭据（OneBot 访问令牌 / 微信 bot_token / QQ AppSecret）要分开存，否则两条
// 同平台的实例会互相覆盖。但密钥表的名字受两端白名单约束（前端 API_SECRET_NAMES、
// Android ByokSecretsPlugin.ALLOWED_NAMES 都是固定清单），不能给每个实例生成一个新名字。
//
// 所以用一个固定名字装整张表：setting:externalSecrets = { "<instanceId>": "<secret>" }。
// 这与 chatProviderKeys 的形状一致（也是一个 JSON map 存在单个键下）。
const externalSecretsName = "externalSecrets"

// externalSecretsRef 是整张凭据表在密钥表里的 ref。
const externalSecretsRef = "setting:" + externalSecretsName

// secretTable 是「按实例 id 存凭据」的读写封装。
type secretTable struct {
	store SecretStore
}

// read 读出整张表。解析失败按空表处理：坏了不该让所有实例都连不上。
func (t secretTable) read() map[string]string {
	out := map[string]string{}
	if t.store == nil {
		return out
	}
	raw := strings.TrimSpace(t.store.Get(externalSecretsRef))
	if raw == "" {
		return out
	}
	if json.Unmarshal([]byte(raw), &out) != nil {
		return map[string]string{}
	}
	return out
}

// get 取某实例的凭据。
func (t secretTable) get(id string) string {
	if t.store == nil || id == "" {
		return ""
	}
	return strings.TrimSpace(t.read()[id])
}

// set 写某实例的凭据。
func (t secretTable) set(id, value string) error {
	if t.store == nil || id == "" {
		return nil
	}
	table := t.read()
	table[id] = value
	return t.write(table)
}

// clear 删掉某实例的凭据（实例被删除时）。
func (t secretTable) clear(id string) error {
	if t.store == nil || id == "" {
		return nil
	}
	table := t.read()
	if _, ok := table[id]; !ok {
		return nil
	}
	delete(table, id)
	return t.write(table)
}

func (t secretTable) write(table map[string]string) error {
	blob, err := json.Marshal(table)
	if err != nil {
		return err
	}
	return t.store.Set(externalSecretsRef, string(blob))
}
