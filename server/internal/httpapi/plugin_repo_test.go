package httpapi

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestParseGitHubRepo(t *testing.T) {
	valid := map[string][2]string{
		"owner/repo":                            {"owner", "repo"},
		"https://github.com/owner/repo":         {"owner", "repo"},
		"https://github.com/owner/repo.git":     {"owner", "repo"},
		"github.com/owner/repo/":                {"owner", "repo"},
		"https://www.github.com/owner/repo?tab": {"owner", "repo"},
		"git@github.com:owner/repo.git":         {"owner", "repo"},
	}
	for input, want := range valid {
		owner, repo, err := parseGitHubRepo(input)
		if err != nil {
			t.Fatalf("%q 解析失败：%v", input, err)
		}
		if owner != want[0] || repo != want[1] {
			t.Fatalf("%q 解析成 %s/%s，期望 %s/%s", input, owner, repo, want[0], want[1])
		}
	}

	invalid := []string{
		"",
		"owner",
		"owner/repo/extra",
		"https://gitlab.com/owner/repo",
		"../repo",
		"owner/..",
		"owner/re po",
		"owner/.hidden",
	}
	for _, input := range invalid {
		if _, _, err := parseGitHubRepo(input); err == nil {
			t.Fatalf("%q 应当被拒绝", input)
		}
	}
}

func TestZipPluginFiles(t *testing.T) {
	t.Run("single top directory", func(t *testing.T) {
		data := buildZip(t, map[string]string{
			"demo-main/":              "",
			"demo-main/manifest.json": `{"id":"demo","entry":"index.js"}`,
			"demo-main/index.js":      "console.log('demo')",
		})
		manifest, files, err := zipPluginFiles(data)
		if err != nil {
			t.Fatalf("解析失败：%v", err)
		}
		if len(manifest) == 0 || !files["manifest.json"] || !files["index.js"] {
			t.Fatalf("剥离顶层目录后的文件不对：%v", files)
		}
		if files["demo-main/index.js"] {
			t.Fatalf("顶层目录没有被剥掉：%v", files)
		}
	})

	t.Run("files at archive root", func(t *testing.T) {
		data := buildZip(t, map[string]string{
			"manifest.json": `{"id":"demo"}`,
			"index.js":      "1",
		})
		_, files, err := zipPluginFiles(data)
		if err != nil {
			t.Fatalf("解析失败：%v", err)
		}
		if !files["manifest.json"] || !files["index.js"] {
			t.Fatalf("根目录文件没有识别出来：%v", files)
		}
	})

	t.Run("missing manifest", func(t *testing.T) {
		data := buildZip(t, map[string]string{"index.js": "1"})
		if _, _, err := zipPluginFiles(data); err == nil {
			t.Fatal("缺少 manifest.json 时应当报错")
		}
	})

	t.Run("multiple top directories", func(t *testing.T) {
		data := buildZip(t, map[string]string{
			"a/manifest.json": `{"id":"demo"}`,
			"b/index.js":      "1",
		})
		if _, _, err := zipPluginFiles(data); err == nil {
			t.Fatal("多顶层目录时应当报错")
		}
	})
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if content != "" {
			if _, err := w.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
