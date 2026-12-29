package main

import (
	"reflect"
	"testing"
)

func TestIsBotAuthorLogin(t *testing.T) {
	cases := []struct {
		login string
		isBot bool
		want  bool
	}{
		{"wajipu", false, false},
		{"dependabot[bot]", false, true},
		{"dependabot", false, true},
		{"app/dependabot", false, true},
		{"renovate[bot]", false, true},
		{"some-bot", true, true},
		{"", false, false},
	}
	for _, tc := range cases {
		if got := isBotAuthorLogin(tc.login, tc.isBot); got != tc.want {
			t.Errorf("isBotAuthorLogin(%q, %v) = %v, want %v", tc.login, tc.isBot, got, tc.want)
		}
	}
}

func TestMergeDiscoveredOrgRepos(t *testing.T) {
	base := []string{"koklam-saas/koklam-plus", "koklam-saas/kmanager"}
	ignore := []string{"koklam-saas/vben", "motor-rental-admin"}

	var items []ghSearchPRItem
	addItem := func(repo, login string, isBot bool) {
		var it ghSearchPRItem
		it.Repository.NameWithOwner = repo
		it.Author.Login = login
		it.Author.IsBot = isBot
		items = append(items, it)
	}
	addItem("koklam-saas/koklam-plus", "wajipu", false)
	addItem("koklam-saas/miniapp-sdk", "wajipu", false)
	addItem("koklam-saas/payment-overview", "wajipu", false)
	addItem("koklam-saas/payment-overview", "wajipu", false)
	addItem("koklam-saas/vben", "wajipu", false)
	addItem("koklam-saas/motor-rental-admin", "wajipu", false)
	addItem("koklam-saas/old-repo", "dependabot[bot]", true)

	got, extra := mergeDiscoveredOrgRepos(base, ignore, items, true)
	want := []string{
		"koklam-saas/koklam-plus",
		"koklam-saas/kmanager",
		"koklam-saas/miniapp-sdk",
		"koklam-saas/payment-overview",
	}
	if !reflect.DeepEqual(got, want) || extra != 2 {
		t.Fatalf("got (%v, extra=%d), want (%v, extra=2)", got, extra, want)
	}
}
