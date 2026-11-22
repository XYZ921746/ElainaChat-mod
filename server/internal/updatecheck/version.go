package updatecheck

// 版本比较与发布资产分类：原本在页面侧（update-check.js），搬到服务端后
// 「有没有新版本」「该下哪个包」只有一个实现 —— APK 也有内嵌服务，不再需要页面自己算一份。

import (
	"regexp"
	"strconv"
	"strings"
)

// Download 是分类后的一条下载项。
type Download struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Current bool   `json:"current"`
	Multi   bool   `json:"multi"`
}

// Summary 是「本次发布 vs 当前版本」的结论。
type Summary struct {
	LatestTag      string     `json:"latestTag"`
	CurrentVersion string     `json:"currentVersion"`
	HasUpdate      bool       `json:"hasUpdate"`
	Comparable     bool       `json:"comparable"`
	PublishedAt    string     `json:"publishedAt"`
	Notes          string     `json:"notes"`
	PageURL        string     `json:"pageUrl"`
	Downloads      []Download `json:"downloads"`
}

var (
	versionHead  = regexp.MustCompile(`^(\d+(?:\.\d+)*)(?:-([0-9A-Za-z.-]+))?$`)
	versionLoose = regexp.MustCompile(`(?:^|[^0-9])(\d+(?:\.\d+)+)(?:-([0-9A-Za-z.-]+))?`)
	httpsOnly    = regexp.MustCompile(`(?i)^https://`)
	digitsOnly   = regexp.MustCompile(`^[0-9]+$`)
	debugNameRe  = regexp.MustCompile(`debug|x86|emulator`)
	sourceNameRe = regexp.MustCompile(`source|src|源码`)
)

type parsedVersion struct {
	nums []int
	pre  string
}

// parseVersion 把 v2.0.1 / 2.0.1-rc.1 解析成可比较的段；解析不了返回 false。
// 宽松兜底：release-2.1.0 / ElainaChat_v2.1.0 里抽第一段数字版本 ——
// Tag 改个前缀就永远看不到更新，比抽错更糟。
func parseVersion(raw string) (parsedVersion, bool) {
	text := strings.TrimSpace(raw)
	text = strings.TrimPrefix(strings.TrimPrefix(text, "v"), "V")
	match := versionHead.FindStringSubmatch(text)
	if match == nil {
		match = versionLoose.FindStringSubmatch(text)
	}
	if match == nil {
		return parsedVersion{}, false
	}
	parts := strings.Split(match[1], ".")
	nums := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return parsedVersion{}, false
		}
		nums = append(nums, n)
	}
	return parsedVersion{nums: nums, pre: match[2]}, true
}

// CompareVersions：a>b 返回 1，a<b 返回 -1，相等 0；任一边解析不了返回 (0,false)。
func CompareVersions(a, b string) (int, bool) {
	x, okX := parseVersion(a)
	y, okY := parseVersion(b)
	if !okX || !okY {
		return 0, false
	}
	length := len(x.nums)
	if len(y.nums) > length {
		length = len(y.nums)
	}
	for i := 0; i < length; i++ {
		var xa, ya int
		if i < len(x.nums) {
			xa = x.nums[i]
		}
		if i < len(y.nums) {
			ya = y.nums[i]
		}
		if xa != ya {
			if xa > ya {
				return 1, true
			}
			return -1, true
		}
	}
	if x.pre == y.pre {
		return 0, true
	}
	// 正式版 > 预发布版。
	if x.pre == "" {
		return 1, true
	}
	if y.pre == "" {
		return -1, true
	}
	return comparePrerelease(x.pre, y.pre), true
}

// comparePrerelease 按 semver 逐段比（数字段 < 字母段）：整串字典序会把 rc.10 判成小于 rc.2。
func comparePrerelease(a, b string) int {
	xa := strings.Split(a, ".")
	ya := strings.Split(b, ".")
	length := len(xa)
	if len(ya) > length {
		length = len(ya)
	}
	for i := 0; i < length; i++ {
		var x, y string
		hasX := i < len(xa)
		hasY := i < len(ya)
		if hasX {
			x = xa[i]
		}
		if hasY {
			y = ya[i]
		}
		if !hasX {
			return -1
		}
		if !hasY {
			return 1
		}
		xn := digitsOnly.MatchString(x)
		yn := digitsOnly.MatchString(y)
		switch {
		case xn && yn:
			xi, _ := strconv.Atoi(x)
			yi, _ := strconv.Atoi(y)
			if xi != yi {
				if xi > yi {
					return 1
				}
				return -1
			}
		case xn:
			return -1
		case yn:
			return 1
		case x != y:
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

// safeHTTPS 只放行 https：Release 内容来自远端，不能让 javascript: 之类的地址进页面。
func safeHTTPS(raw string) string {
	text := strings.TrimSpace(raw)
	if httpsOnly.MatchString(text) {
		return text
	}
	return ""
}

func assetURL(a Asset) string { return safeHTTPS(a.URL) }

func assetNameLower(a Asset) string { return strings.ToLower(a.Name) }

type classified struct {
	apk     []Asset
	desktop []Asset
	source  []Asset
}

// classifyAssets 按扩展名分三类：apk = 手机版（有正式包时滤掉 debug / 模拟器）、
// desktop = .exe 与便携 .zip、source = 发布者上传的 source*.zip。
func classifyAssets(release *Release) classified {
	out := classified{}
	if release == nil {
		return out
	}
	var allAPK []Asset
	var desktop []Asset
	var source []Asset
	for _, asset := range release.Assets {
		if assetURL(asset) == "" {
			continue
		}
		name := assetNameLower(asset)
		switch {
		case strings.HasSuffix(name, ".apk"):
			allAPK = append(allAPK, asset)
		case (strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".zip")) && !sourceNameRe.MatchString(name):
			desktop = append(desktop, asset)
		}
		if strings.HasSuffix(name, ".zip") && sourceNameRe.MatchString(name) {
			source = append(source, asset)
		}
	}
	releaseAPK := make([]Asset, 0, len(allAPK))
	for _, asset := range allAPK {
		if !debugNameRe.MatchString(assetNameLower(asset)) {
			releaseAPK = append(releaseAPK, asset)
		}
	}
	if len(releaseAPK) > 0 {
		out.apk = releaseAPK
	} else {
		out.apk = allAPK
	}
	// 桌面包里 exe 排在 zip 前面（安装包比便携包更常用）。
	exe := make([]Asset, 0, len(desktop))
	zip := make([]Asset, 0, len(desktop))
	for _, asset := range desktop {
		if strings.HasSuffix(assetNameLower(asset), ".exe") {
			exe = append(exe, asset)
			continue
		}
		zip = append(zip, asset)
	}
	out.desktop = append(exe, zip...)
	if len(source) > 0 {
		out.source = source[:1]
	}
	return out
}

// currentIndexFor 该组里哪个条目算「当前平台」：只有一个就认它，认不出不硬标。
func currentIndexFor(group string, count int, edition string) int {
	if count == 0 {
		return -1
	}
	switch group {
	case "apk":
		if edition == "apk" {
			return 0
		}
	case "source":
		if edition == "web" {
			return 0
		}
	case "desktop":
		if edition == "windows" {
			return 0
		}
	}
	return -1
}

var groupOrder = []string{"apk", "desktop", "source"}

var groupLabel = map[string]string{
	"apk":     "安卓 APK",
	"desktop": "电脑版",
	"source":  "源码",
}

// BuildSummary 把一次 Release 结论化成页面直接可渲染的形状（含 hasUpdate 与下载分组）。
func BuildSummary(release *Release, currentVersion, edition, pageURL string) Summary {
	summary := Summary{
		CurrentVersion: strings.TrimSpace(currentVersion),
		Downloads:      []Download{},
	}
	if release != nil {
		summary.LatestTag = strings.TrimSpace(release.Tag)
		summary.PublishedAt = release.PublishedAt
		summary.Notes = release.Notes
	}
	if page := safeHTTPS(pageURL); page != "" {
		summary.PageURL = page
	}
	if cmp, ok := CompareVersions(summary.LatestTag, summary.CurrentVersion); ok {
		summary.Comparable = true
		summary.HasUpdate = cmp > 0
	}

	classified := classifyAssets(release)
	type group struct {
		key   string
		items []Asset
	}
	groups := []group{}
	for _, key := range groupOrder {
		var items []Asset
		switch key {
		case "apk":
			items = classified.apk
		case "desktop":
			items = classified.desktop
		default:
			items = classified.source
		}
		if len(items) > 0 {
			groups = append(groups, group{key: key, items: items})
		}
	}
	// 当前平台的组排前面。
	currentAt := map[string]int{}
	for _, g := range groups {
		currentAt[g.key] = currentIndexFor(g.key, len(g.items), edition)
	}
	for i := 1; i < len(groups); i++ {
		for j := i; j > 0; j-- {
			leftHas := currentAt[groups[j-1].key] >= 0
			rightHas := currentAt[groups[j].key] >= 0
			if leftHas || !rightHas {
				break
			}
			groups[j-1], groups[j] = groups[j], groups[j-1]
		}
	}
	for _, g := range groups {
		multi := len(g.items) > 1
		for i, asset := range g.items {
			summary.Downloads = append(summary.Downloads, Download{
				Key: g.key, Label: groupLabel[g.key], Name: asset.Name,
				URL: assetURL(asset), Current: i == currentAt[g.key], Multi: multi,
			})
		}
	}
	return summary
}
