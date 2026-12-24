package plugin

import "testing"

func TestParseManifestInfo(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantID    string
		wantEntry string
		wantName  string
		wantErr   bool
	}{
		{
			name:      "full",
			raw:       `{"id":"demo","name":"演示","version":"1.2.3","entry":"main.js"}`,
			wantID:    "demo",
			wantEntry: "main.js",
			wantName:  "演示",
		},
		{
			name:      "default entry and name",
			raw:       `{"id":"demo","version":"1.0.0"}`,
			wantID:    "demo",
			wantEntry: "index.js",
			wantName:  "demo",
		},
		{
			name:    "missing id",
			raw:     `{"name":"演示"}`,
			wantErr: true,
		},
		{
			name:    "invalid id",
			raw:     `{"id":"../demo"}`,
			wantErr: true,
		},
		{
			name:    "invalid entry",
			raw:     `{"id":"demo","entry":"../index.js"}`,
			wantErr: true,
		},
		{
			name:    "invalid server declaration",
			raw:     `{"id":"demo","server":{"capabilities":["route-register"]}}`,
			wantErr: true,
		},
		{
			name:      "valid server declaration",
			raw:       `{"id":"demo","server":{"entry":"server.mjs","routes":["/api/demo"],"capabilities":["route-register"]}}`,
			wantID:    "demo",
			wantEntry: "index.js",
			wantName:  "demo",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, err := ParseManifestInfo([]byte(tc.raw))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际得到 %+v", info)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败：%v", err)
			}
			if info.ID != tc.wantID || info.Entry != tc.wantEntry || info.Name != tc.wantName {
				t.Fatalf("结果不符：%+v", info)
			}
		})
	}
}
