package main

import (
	"reflect"
	"testing"
)

func TestExtractReleaseSHAFromImage(t *testing.T) {
	cases := []struct {
		img  string
		want string
	}{
		{"koklam/ruoyi-server:release-a6d8d232a-205eb295e", "a6d8d232a"},
		{"koklam/ruoyi-server:release-decc5e1f5", "decc5e1f5"},
		{"koklam/edge-rpc-gateway:release-c8a704d86", "c8a704d86"},
		{"koklam-plus:beta-local-12345678", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := extractReleaseSHAFromImage(tc.img); got != tc.want {
			t.Errorf("extractReleaseSHAFromImage(%q) = %q, want %q", tc.img, got, tc.want)
		}
	}
}

func TestClassifyReleaseChangedFiles(t *testing.T) {
	files := []string{
		"sql/update/20261229_164_foo.sql",
		"ruoyi-modules/ruoyi-pos/src/Main.java",
		"ruoyi-extend/ruoyi-realtime-gateway/cmd/realtime-gateway/main.go",
		"ruoyi-extend/ruoyi-edge-gateway/main.go",
		"README.md",
	}
	sqls, hasJ, hasR, hasE := classifyReleaseChangedFiles(files)
	wantSQL := []string{"sql/update/20261229_164_foo.sql"}
	if !reflect.DeepEqual(sqls, wantSQL) || !hasJ || !hasR || !hasE {
		t.Fatalf("got sql=%v java=%v rt=%v edge=%v", sqls, hasJ, hasR, hasE)
	}
}
