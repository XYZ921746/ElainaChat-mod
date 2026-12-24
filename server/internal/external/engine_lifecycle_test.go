package external

import (
	"testing"
	"time"
)

// 重启不能固定等满 3 秒：Start 先走 Stop 取消 ctx、关闭旧连接并清 running，
// waitStopped 才能立刻返回。这个用例守卫的是「保存一次配置不把界面卡住」。
func TestOneBotRestartDoesNotWaitForTimeout(t *testing.T) {
	e := newOneBotEngine(Logger{}, nil, newHistoryStore(), nil)
	cfg := Instance{ID: "restart", Platform: PlatformOneBotV11, Enabled: true, WSURL: "ws://127.0.0.1:1"}
	e.Start(cfg, DefaultConfig())
	time.Sleep(50 * time.Millisecond)

	started := time.Now()
	e.Start(cfg, DefaultConfig())
	elapsed := time.Since(started)
	e.Stop()

	if elapsed > time.Second {
		t.Fatalf("重启等待 %s，旧连接没有被 Stop 关掉", elapsed)
	}
}

// 删除实例时必须取消扫码轮询：否则扫码确认会把已删除的实例重新写回配置。
func TestManagerApplyCancelsLoginOnRemoval(t *testing.T) {
	m := New(Logger{}, nil, nil)
	m.Apply(Config{Instances: []Instance{{ID: "w", Platform: PlatformWeChat}}})
	entry := m.entry("w")
	if entry == nil || entry.wechat == nil {
		t.Fatal("实例没有创建微信引擎")
	}
	stop := make(chan struct{})
	entry.wechat.loginMu.Lock()
	entry.wechat.loginStop = stop
	entry.wechat.loginMu.Unlock()

	m.Apply(Config{})

	select {
	case <-stop:
	default:
		t.Fatal("删除实例时没有取消扫码轮询")
	}
}
