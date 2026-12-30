//go:build !unix && !windows && !js

package vault

func lockVaultPath(path string) (func(), error) {
	return lockPathInProcess(path), nil
}
