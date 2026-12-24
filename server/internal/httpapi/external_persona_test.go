package httpapi

import (
	"strings"
	"testing"

	"elainachat/server/internal/external"
	"elainachat/server/internal/store"
)

// 外部接口的人设按「会话人设」口径解析：指定卡优先，空/失效 id 回落全局当前卡；
// 实例的独立世界观与人设补充拼在卡后面，三个平台共用这一份拼接。
func TestExternalSystemPromptPersona(t *testing.T) {
	s, _ := newTestServer(t)
	cards := `[{"id":"card_a","name":"伊蕾娜","title":"灰之魔女","worldSetting":"卡里的世界","characterPrompt":"卡里的人设"},{"id":"card_b","name":"贝丝","title":"","worldSetting":"贝丝的世界","characterPrompt":"贝丝设定"}]`
	current := "card_b"
	if _, err := s.store.MergeAndSave(map[string]*string{
		store.CharacterListKey:    &cards,
		store.CharacterCurrentKey: &current,
	}); err != nil {
		t.Fatalf("写入人设卡失败：%v", err)
	}

	// 没绑定卡：跟随全局当前卡。
	p := s.buildExternalSystemPrompt(external.PromptContext{Scene: "当前是私聊。"})
	if !strings.Contains(p, "贝丝") || !strings.Contains(p, "贝丝设定") || strings.Contains(p, "伊蕾娜") {
		t.Fatalf("空 cardId 应跟随当前卡贝丝：%s", p)
	}
	if !strings.Contains(p, "当前是私聊") {
		t.Fatalf("场景说明应保留：%s", p)
	}

	// 绑定指定卡：用绑定的那张，而不是当前卡。
	p = s.buildExternalSystemPrompt(external.PromptContext{CardID: "card_a", Scene: "当前是群聊。"})
	if !strings.Contains(p, "伊蕾娜") || !strings.Contains(p, "灰之魔女") || !strings.Contains(p, "卡里的世界") || !strings.Contains(p, "卡里的人设") {
		t.Fatalf("指定 cardId 应用绑定的卡：%s", p)
	}

	// 绑定的卡被删：回落到当前卡。
	p = s.buildExternalSystemPrompt(external.PromptContext{CardID: "card_gone", Scene: "当前是私聊。"})
	if !strings.Contains(p, "贝丝") {
		t.Fatalf("失效 cardId 应回落当前卡：%s", p)
	}

	// 独立世界观 / 独立人设补充是实例级覆盖，与卡内容一起注入。
	p = s.buildExternalSystemPrompt(external.PromptContext{
		CardID:          "card_a",
		WorldSetting:    "独立世界观内容",
		CharacterPrompt: "独立人设补充内容",
		Scene:           "当前是私聊。",
	})
	for _, want := range []string{"伊蕾娜", "【独立世界观】", "独立世界观内容", "【独立人设补充】", "独立人设补充内容"} {
		if !strings.Contains(p, want) {
			t.Fatalf("缺少 %q：%s", want, p)
		}
	}
}
