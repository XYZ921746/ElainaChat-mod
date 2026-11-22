package updatecheck

import "testing"

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.2.1", "2.2.0", 1},
		{"v2.2.0", "2.2.1", -1},
		{"2.2.0", "2.2.0", 0},
		{"2.10.0", "2.9.9", 1},
		{"2.2", "2.2.0", 0},
		{"2.2.1", "2.2.1-rc.1", 1},
		{"2.2.1-rc.1", "2.2.1", -1},
		{"2.2.1-rc.10", "2.2.1-rc.2", 1},
		{"release-2.3.0", "2.2.9", 1},
		{"ElainaChat_v2.3.0", "2.2.9", 1},
	}
	for _, tc := range cases {
		got, ok := CompareVersions(tc.a, tc.b)
		if !ok {
			t.Fatalf("%s vs %s 应可比较", tc.a, tc.b)
		}
		if got != tc.want {
			t.Fatalf("%s vs %s = %d，期望 %d", tc.a, tc.b, got, tc.want)
		}
	}
	if _, ok := CompareVersions("garbage", "2.0.0"); ok {
		t.Fatal("解析不了应返回不可比较")
	}
}

func TestBuildSummaryHasUpdate(t *testing.T) {
	release := &Release{
		Tag: "v2.3.0", PublishedAt: "2026-11-20", Notes: "notes", URL: "https://example.com/release",
		Assets: []Asset{
			{Name: "app-arm64.apk", URL: "https://example.com/a.apk"},
			{Name: "app-x86-debug.apk", URL: "https://example.com/d.apk"},
			{Name: "setup.exe", URL: "https://example.com/s.exe"},
			{Name: "portable.zip", URL: "https://example.com/p.zip"},
			{Name: "source.zip", URL: "https://example.com/src.zip"},
			{Name: "insecure.apk", URL: "http://example.com/bad.apk"},
		},
	}
	summary := BuildSummary(release, "2.2.1", "apk", "https://example.com/release")
	if !summary.HasUpdate || !summary.Comparable || summary.LatestTag != "v2.3.0" {
		t.Fatalf("hasUpdate 判定不对：%+v", summary)
	}
	if summary.PageURL != "https://example.com/release" {
		t.Fatalf("页面地址不对：%q", summary.PageURL)
	}
	// debug 包被滤掉、http 链接被丢弃。
	for _, d := range summary.Downloads {
		if d.Name == "app-x86-debug.apk" {
			t.Fatal("debug 包不该出现在正式发布里")
		}
		if d.Name == "insecure.apk" {
			t.Fatal("非 https 链接应被丢弃")
		}
	}
	// 当前平台（apk）的条目排在最前且标 current。
	if len(summary.Downloads) == 0 || summary.Downloads[0].Key != "apk" || !summary.Downloads[0].Current {
		t.Fatalf("apk 应排首位且标当前：%+v", summary.Downloads)
	}
	// 桌面组里 exe 在 zip 前。
	var desktopNames []string
	for _, d := range summary.Downloads {
		if d.Key == "desktop" {
			desktopNames = append(desktopNames, d.Name)
		}
	}
	if len(desktopNames) != 2 || desktopNames[0] != "setup.exe" {
		t.Fatalf("桌面组顺序不对：%v", desktopNames)
	}
}

func TestBuildSummaryNoUpdateAndUncomparable(t *testing.T) {
	release := &Release{Tag: "v2.2.1", Assets: []Asset{{Name: "a.apk", URL: "https://x/a.apk"}}}
	summary := BuildSummary(release, "2.2.1", "windows", "")
	if summary.HasUpdate {
		t.Fatal("同版本不该报有更新")
	}
	if summary.Comparable != true {
		t.Fatal("同版本应可比较")
	}
	// 当前形态是 windows，但只有 apk 包：不硬标 current。
	for _, d := range summary.Downloads {
		if d.Current {
			t.Fatalf("没有 windows 包时不该标 current：%+v", d)
		}
	}
	// 不可比较时 comparable=false 且不报更新。
	summary = BuildSummary(&Release{Tag: "nightly"}, "2.2.1", "web", "")
	if summary.Comparable || summary.HasUpdate {
		t.Fatalf("不可比较时不该报更新：%+v", summary)
	}
}

func TestBuildSummaryNilRelease(t *testing.T) {
	summary := BuildSummary(nil, "2.2.1", "web", "")
	if summary.HasUpdate || len(summary.Downloads) != 0 {
		t.Fatalf("无发布时应是空结论：%+v", summary)
	}
	if summary.Downloads == nil {
		t.Fatal("downloads 应是空数组而不是 null")
	}
}
