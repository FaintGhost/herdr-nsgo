package main

import "testing"

func TestPlainQuotePreview(t *testing.T) {
	cases := map[string]string{
		"收到第 3 条：**第三条**\n- 目录里有 `hello.txt`\n```go\nfmt.Println(1)\n```": "收到第 3 条：第三条 目录里有 hello.txt fmt.Println(1)",
		"## 标题\n> 引文\n* 项目": "标题 引文 项目",
		"普通文字":              "普通文字",
	}
	for in, want := range cases {
		if got := plainQuotePreview(in); got != want {
			t.Errorf("plainQuotePreview(%q) = %q, want %q", in, got, want)
		}
	}
}
