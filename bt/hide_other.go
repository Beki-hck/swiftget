//go:build !windows

package bt

func hide(string) {}

func hidden(string) bool { return false }

func allHidden(string) bool { return false }

func unhide(string) {}
