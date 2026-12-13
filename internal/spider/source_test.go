package spider

import (
	"testing"
)

func TestEscapeRepoPath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"src", "src"},
		{"src/manipulation", "src/manipulation"},
		{"a b/c.js", "a%20b/c.js"},
		{"/x/y/", "x/y"},
	}
	for _, c := range cases {
		if got := escapeRepoPath(c.in); got != c.want {
			t.Errorf("escapeRepoPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFlattenJSDelivrPaths(t *testing.T) {
	nodes := []jsDelivrNode{
		{
			Name: "src", Type: "directory",
			Files: []jsDelivrNode{
				{Name: "ajax.js", Type: "file", Size: 12},
				{
					Name: "manipulation", Type: "directory",
					Files: []jsDelivrNode{
						{Name: "var", Type: "directory", Files: []jsDelivrNode{
							{Name: "rscript.js", Type: "file", Size: 5},
						}},
					},
				},
			},
		},
	}
	var flat []jsDelivrNode
	flattenJSDelivr(nodes, "", &flat)
	if len(flat) != 5 {
		t.Fatalf("节点数 = %d, want 5", len(flat))
	}
	want := []string{"src", "src/ajax.js", "src/manipulation", "src/manipulation/var", "src/manipulation/var/rscript.js"}
	for i, p := range want {
		if flat[i].Path != p {
			t.Errorf("flat[%d].Path = %q, want %q", i, flat[i].Path, p)
		}
	}
}
