package main

import (
	"fmt"
	"os"
	"testing"
)

// The shared library has no command line. MyGo redirects stdout to logcat.
func TestMain(m *testing.M) {
	if err := os.Chdir(os.Getenv("HOME")); err != nil {
		panic(err)
	}
	out, err := os.Create("tests.log")
	if err != nil {
		panic(err)
	}
	os.Stdout, os.Stderr = out, out
	os.Args = []string{"client.test", "-test.v", "-test.timeout=90s"}
	// The runner executes the complementary set in adb shell. Those
	// tests start loopback HTTP servers and need socket access.
	os.Args = append(os.Args, "-test.skip="+os.Getenv("GOTUBE_SOCKET_TESTS"))
	code := m.Run()
	fmt.Fprintln(out, "GOTUBE_TEST_EXIT", code)
	out.Close()
	select {} // Let Instrumentation.finish terminate the process.
}
