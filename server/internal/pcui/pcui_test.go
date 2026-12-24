package pcui

import (
	"encoding/base64"
	"runtime"
	"strings"
	"testing"
)

func TestRunRejectsUnknownAction(t *testing.T) {
	res := Run("电脑飞起来", nil)
	if res.OK || !strings.Contains(res.Text, "未知的电脑操作") {
		t.Fatalf("未知动作应被拒绝：%+v", res)
	}
}

func TestWindowParamRequired(t *testing.T) {
	for _, action := range []string{ActionScreenshot, ActionTree, ActionClick, ActionType, ActionKey, ActionDrag, ActionScroll, ActionActivate} {
		res := Run(action, map[string]any{"x": 1, "y": 1})
		if res.OK || !strings.Contains(res.Text, "需要窗口") {
			t.Fatalf("%s 缺窗口参数应报错：%+v", action, res)
		}
	}
}

func TestClickArgValidation(t *testing.T) {
	res := Run(ActionClick, map[string]any{"window": "w:1"})
	if res.OK || !strings.Contains(res.Text, "需要坐标") {
		t.Fatalf("缺坐标应报错：%+v", res)
	}
	res = Run(ActionClick, map[string]any{"window": "w:1", "x": 1, "y": 2, "button": "bogus"})
	if res.OK || !strings.Contains(res.Text, "不认识的鼠标按钮") {
		t.Fatalf("未知按钮应报错：%+v", res)
	}
	res = Run(ActionClick, map[string]any{"window": "不合法id", "x": 1, "y": 2})
	if res.OK {
		t.Fatalf("非法窗口 id 应报错：%+v", res)
	}
}

func TestDragAndScrollValidation(t *testing.T) {
	if res := Run(ActionDrag, map[string]any{"window": "w:1", "x": 1, "y": 2}); res.OK || !strings.Contains(res.Text, "需要起点") {
		t.Fatalf("缺终点应报错：%+v", res)
	}
	if res := Run(ActionScroll, map[string]any{"window": "w:1", "x": 1, "y": 2}); res.OK || !strings.Contains(res.Text, "方向") {
		t.Fatalf("缺方向应报错：%+v", res)
	}
	if res := Run(ActionScroll, map[string]any{"window": "w:1", "x": 1, "y": 2, "direction": "左"}); res.OK || !strings.Contains(res.Text, "up 或 down") {
		t.Fatalf("非法方向应报错：%+v", res)
	}
}

func TestTypeAndKeyAndOpenValidation(t *testing.T) {
	if res := Run(ActionType, map[string]any{"window": "w:1", "text": "  "}); res.OK || !strings.Contains(res.Text, "需要 text") {
		t.Fatalf("空文本应被拒绝：%+v", res)
	}
	long := strings.Repeat("字", MaxTextRunes+1)
	if res := Run(ActionType, map[string]any{"window": "w:1", "text": long}); res.OK || !strings.Contains(res.Text, "过长") {
		t.Fatalf("超长文本应被拒绝：%+v", res)
	}
	if res := Run(ActionKey, map[string]any{"window": "w:1"}); res.OK || !strings.Contains(res.Text, "需要 key") {
		t.Fatalf("空按键应被拒绝：%+v", res)
	}
	if res := Run(ActionOpen, nil); res.OK || !strings.Contains(res.Text, "需要 target") {
		t.Fatalf("空目标应被拒绝：%+v", res)
	}
	if res := Run(ActionOpen, map[string]any{"target": "a\nb"}); res.OK || !strings.Contains(res.Text, "不合法") {
		t.Fatalf("含换行的目标应被拒绝：%+v", res)
	}
}

func TestWaitClampsToMin(t *testing.T) {
	res := Run(ActionWait, map[string]any{"ms": -5})
	if !res.OK || !strings.Contains(res.Text, "1 毫秒") {
		t.Fatalf("等待下限应夹到 1 毫秒：%+v", res)
	}
}

func TestWindowsReadOnlyActions(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("电脑屏幕操作只支持 Windows")
	}
	status := Run(ActionStatus, nil)
	if !status.OK || !strings.Contains(status.Text, "屏幕") {
		t.Fatalf("电脑状态失败：%+v", status)
	}
	wins := Run(ActionWindows, nil)
	if !wins.OK || !strings.Contains(wins.Text, "窗口") {
		t.Fatalf("电脑窗口列表失败：%+v", wins)
	}
	var target *WindowInfo
	for i := range wins.Windows {
		if wins.Windows[i].Foreground {
			w := wins.Windows[i]
			target = &w
			break
		}
	}
	if target == nil && len(wins.Windows) > 0 {
		w := wins.Windows[0]
		target = &w
	}
	if target == nil {
		t.Skip("当前没有可见窗口，跳过截图/控件树")
	}
	if !strings.HasPrefix(target.ID, "w:") {
		t.Fatalf("窗口缺少 id：%+v", *target)
	}
	if target.Minimized || target.Height <= 0 {
		t.Skip("目标窗口最小化或不可见，跳过截图")
	}
	shot := Run(ActionScreenshot, map[string]any{"window": target.ID})
	if shot.OK {
		if shot.ImageBase64 == "" || shot.ImageMime != "image/jpeg" {
			t.Fatalf("截图缺少图片数据：%+v", shot)
		}
		raw, err := base64.StdEncoding.DecodeString(shot.ImageBase64)
		if err != nil || len(raw) < 1000 {
			t.Fatalf("截图数据无效：err=%v len=%d", err, len(raw))
		}
		if raw[0] != 0xFF || raw[1] != 0xD8 {
			t.Fatalf("截图不是 JPEG（魔数 %x %x）", raw[0], raw[1])
		}
	}
	// 控件树：有 UIAutomation 就返回列表或"没有可读元素"，不应报错
	tree := Run(ActionTree, map[string]any{"window": target.ID, "max_elements": 50})
	if !tree.OK {
		t.Fatalf("电脑控件树失败：%+v", tree)
	}
	for _, e := range tree.Elems {
		if e.Ref < 1 || e.Name == "" || e.W <= 0 || e.H <= 0 {
			t.Fatalf("控件树元素不合法：%+v", e)
		}
	}
}
