package service

import "os"

func openTrainingSource(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY, 0)
}

func openTrainingPartial(root *os.Root, name string) (*os.File, error) {
	if info, err := root.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return nil, ErrAssetInvalid
	}
	return root.OpenFile(name, os.O_RDWR|os.O_CREATE, 0600)
}
