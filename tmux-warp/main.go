// Command tmux-warp searches the pane for a char or word and moves the
// copy-mode cursor to the match whose label the user types.
package main

import (
	"context"
	"fmt"
	"os"
)

var version = "dev"

func main() {
	args := os.Args[1:]
	if len(args) >= 1 && args[0] == "--version" {
		fmt.Println(version)
		return
	}

	initDebugLog()

	// The search query is read from the @warp_query tmux option, set by the
	// shell wrapper's command-prompt. Any positional argument from an older
	// wrapper is ignored.
	if err := run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "tmux-warp: %v\n", err)
		os.Exit(1)
	}
}
