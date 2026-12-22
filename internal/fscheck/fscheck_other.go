//go:build !linux && !darwin && !windows

package fscheck

func detect(string) (Info, error) { return Info{Type: unknownType}, nil }
