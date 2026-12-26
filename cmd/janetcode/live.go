package main

import "github.com/xmonader/janetcode/internal/webui"

// liveWebOptions tells a web server that it is a live session of another.
func liveWebOptions(opts *webui.Options, child *webui.Child) {
	opts.Child = child
}
