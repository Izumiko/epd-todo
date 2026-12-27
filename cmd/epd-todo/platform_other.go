//go:build !windows

package main

func defaultBaseDir() string {
	return "."
}

func defaultLogPath(baseDir string) string {
	return ""
}

func acquireSingleInstance(name string) (func(), bool, error) {
	return func() {}, false, nil
}

func openTarget(target string) error {
	return nil
}

func runPlatformLoop(deps appDeps) error {
	select {
	case err := <-deps.httpErrCh:
		return err
	case <-deps.ctx.Done():
		return nil
	}
}
