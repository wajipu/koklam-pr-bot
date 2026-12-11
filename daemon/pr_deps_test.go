package main

import (
	"testing"
)

func TestParseUpstreamPRDeps(t *testing.T) {
	cases := []struct {
		name     string
		selfRepo string
		selfNum  int
		body     string
		want     []string
	}{
		{
			name:     "soybean_46_real_body",
			selfRepo: "koklam-saas/soybean",
			selfNum:  46,
			body: `Refs koklam-saas/koklam-plus#196

## 改动
- 新增收款开通入口

## 合入顺序

配套后端 https://github.com/koklam-saas/koklam-plus/pull/197 需要先完成 Beta 数据库迁移与审计。此前本 PR 保持 Draft，待后端就绪后再转为 Ready。`,
			want: []string{"koklam-saas/koklam-plus#197"},
		},
		{
			name:     "soybean_26_and_kservice_40_real_body",
			selfRepo: "koklam-saas/kservice",
			selfNum:  40,
			body: `## 影响范围
POS 收银和会话内的会员、订单、退款入口。
依赖云端 5B https://github.com/koklam-saas/koklam-plus/pull/144。云端完成 Beta 迁移、合入和部署后安排本端合入，本 PR 保持 Draft 供评审。`,
			want: []string{"koklam-saas/koklam-plus#144"},
		},
		{
			name:     "explicit_html_comment_multiple",
			selfRepo: "koklam-saas/kmanager",
			selfNum:  90,
			body: `## Summary
<!-- depends-on: koklam-saas/koklam-plus#197, koklam-saas/local-server-ddd#55 -->`,
			want: []string{"koklam-saas/koklam-plus#197", "koklam-saas/local-server-ddd#55"},
		},
		{
			name:     "hold_draft_opt_out_is_respected",
			selfRepo: "koklam-saas/koklam-plus",
			selfNum:  95,
			body: `Phase 2 M1 草稿 PR，**一期上线与 Beta DBX 迁移双跑核验前暂不合并**。
配套后端 https://github.com/koklam-saas/koklam-plus/pull/90`,
			want: nil,
		},
		{
			name:     "issue_refs_without_pull_url_ignored",
			selfRepo: "koklam-saas/soybean",
			selfNum:  50,
			body: `Refs koklam-saas/koklam-plus#196
关联 Issue: #68
配套文档见 koklam-docs`,
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseUpstreamPRDeps(tc.selfRepo, tc.selfNum, tc.body)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i].Key() != tc.want[i] {
					t.Fatalf("got[%d]=%s, want %s", i, got[i].Key(), tc.want[i])
				}
			}
		})
	}
}
