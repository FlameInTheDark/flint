package workspace

import (
	"fmt"
	"testing"
)

func BenchmarkFlattenVisible20k(b *testing.B) {
	root := &TreeNode{Name: "r", Path: "/r", IsDir: true, Loaded: true, Expanded: true}
	for d := 0; d < 5; d++ {
		sub := &TreeNode{Name: fmt.Sprintf("p%d", d), Path: fmt.Sprintf("/r/p%d", d), IsDir: true, Loaded: true, Expanded: true, Parent: root}
		for i := 0; i < 4000; i++ {
			sub.Children = append(sub.Children, &TreeNode{Name: fmt.Sprintf("f%04d.go", i), Path: fmt.Sprintf("/r/p%d/f%04d.go", d, i), Parent: sub})
		}
		root.Children = append(root.Children, sub)
	}
	var out []treeRow
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out = out[:0]
		flattenVisible(root, 0, &out)
	}
}
