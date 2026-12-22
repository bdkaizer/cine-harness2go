//go:build ignore

package main

import (
	"fmt"
	"os/exec"
	"strings"
)

// Prints a compact summary of workspace git status, diffstat, gofmt status, and go vet.
func main() {
	run := func(title string, name string, args ...string) {
		fmt.Printf("=== %s ===\n", title)
		cmd := exec.Command(name, args...)
		out, err := cmd.CombinedOutput()
		txt := strings.TrimSpace(string(out))
		if txt != "" {
			fmt.Println(txt)
		}
		if err != nil {
			fmt.Printf("(exit error: %v)\n", err)
		}
	}
	run("git status", "git", "status", "--short")
	run("git diff --stat", "git", "diff", "--stat")
	run("gofmt -l", "gofmt", "-l", ".")
	run("go vet", "go", "vet", "./...")
}
