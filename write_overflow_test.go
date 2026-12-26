package gopcxmlda

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"testing"
)

type (
	cyclicSlice   []interface{}
	cyclicLevel   []cyclicLevel
	cyclicPointer *cyclicPointer
	cyclicStruct  struct{ Next *cyclicStruct }
)

// endlessValues returns values that a walk without a limit doesn't get to the end of, or only
// with more stack than a goroutine may have.
func endlessValues() map[string]interface{} {
	slice := []interface{}{1, nil}
	slice[1] = slice
	named := cyclicSlice{1, nil}
	named[1] = named
	level := cyclicLevel{nil}
	level[0] = level
	mapping := map[string]interface{}{}
	mapping["a"] = mapping
	var pointer cyclicPointer
	pointer = &pointer
	structure := &cyclicStruct{}
	structure.Next = structure
	var deep []interface{}
	for i := 0; i < 3_000_000; i++ {
		deep = []interface{}{deep}
	}
	return map[string]interface{}{
		"slice":                  slice,
		"named []interface{}":    named,
		"slice of its own type":  level,
		"pointer to a slice":     &slice,
		"pointer in a slice":     []interface{}{&slice},
		"map":                    mapping,
		"map in a slice":         []interface{}{mapping},
		"pointer":                pointer,
		"pointer to itself in a": []interface{}{pointer},
		"struct":                 *structure,
		"struct in a slice":      []interface{}{structure, *structure},
		"3,000,000 levels":       deep,
		"3,000,000 levels, ptr":  &deep,
	}
}

// inChildProcess runs the calling test, t, once more in a process of its own and reports
// false there, where the caller goes on. A stack overflow is a fatal error that recover
// doesn't catch: in this process it would end the test binary and hide the results of all
// other tests. Here it is a failure that shows the last line the child printed, which should
// name the case.
func inChildProcess(t *testing.T) bool {
	const env = "GOPCXMLDA_TEST_CHILD"
	if os.Getenv(env) == t.Name() {
		debug.SetMaxStack(64 << 20) // to fail before a gigabyte is used
		return false
	}
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(executable, "-test.run=^"+t.Name()+"$", "-test.v")
	child.Env = append(os.Environ(), env+"="+t.Name())
	output, err := child.CombinedOutput()
	if text := string(output); err != nil {
		if before, _, overflow := strings.Cut(text, "runtime: goroutine stack exceeds"); overflow {
			lines := strings.Split(strings.TrimSpace(before), "\n")
			t.Fatalf("stack overflow at: %s", lines[len(lines)-1])
		}
		t.Fatalf("%v:\n%.4000s", err, text)
	} else if !strings.Contains(text, "--- PASS: "+t.Name()) {
		t.Fatalf("the child process didn't run the test:\n%.4000s", text)
	}
	return true
}

// TestWriteOfAnEndlessValueIsAnError checks that no value overflows the stack, whatever its
// declared type: each is an error, and nothing is sent.
func TestWriteOfAnEndlessValueIsAnError(t *testing.T) {
	if inChildProcess(t) {
		return
	}
	discardLog(t)
	r := newWriteRecorder(t)
	values := endlessValues()
	types := append([]string{"", "ArrayOfUnsignedByte", "ArrayOfFoo", "Foo"}, append(scalarTypes, arrayTypes...)...)
	for _, typ := range types {
		for name, value := range values {
			fmt.Printf("%s as %q\n", name, typ)
			// The value isn't printed on failure, as that would overflow the stack, too.
			if r.send(t, TValue{Type: typ, Value: value}) == nil {
				t.Errorf("%s as %q: expected an error", name, typ)
			}
			nested := []interface{}{[]interface{}{value}}
			if r.send(t, TValue{Type: typ, Value: nested}) == nil {
				t.Errorf("%s as %q, nested: expected an error", name, typ)
			}
		}
	}
}

// TestEndlessOptionIsAnError checks the same for the values of an options map, for every
// method that has one.
func TestEndlessOptionIsAnError(t *testing.T) {
	if inChildProcess(t) {
		return
	}
	discardLog(t)
	r := newWriteRecorder(t)
	ctx, items := context.Background(), []TItem{{ItemName: "Plant/A", Value: TValue{Value: 1}}}
	calls := map[string]func(options map[string]interface{}) error{
		"Read": func(options map[string]interface{}) error {
			_, err := r.server.Read(ctx, items, new(string), new([]string), "", options)
			return err
		},
		"Write": func(options map[string]interface{}) error {
			_, err := r.server.Write(ctx, items, new(string), new([]string), "", options)
			return err
		},
		"Subscribe": func(options map[string]interface{}) error {
			_, err := r.server.Subscribe(ctx, items, new(string), new([]string), "", false, 0, options)
			return err
		},
		"SubscriptionPolledRefresh": func(options map[string]interface{}) error {
			_, err := r.server.SubscriptionPolledRefresh(ctx, "sub1", 0, "", new(string), options, TServerTime{})
			return err
		},
	}
	for name, value := range endlessValues() {
		for method, call := range calls {
			for _, key := range []string{"LocaleID", "MaxAge"} {
				fmt.Printf("%s as option %s of %s\n", name, key, method)
				err := call(map[string]interface{}{key: value})
				if err == nil || !strings.Contains(err.Error(), key) || r.requests != 0 {
					t.Errorf("%s as option %s of %s: expected an error naming the option and no request, got %.300v, %d requests",
						name, key, method, err, r.requests)
				}
				r.requests = 0
			}
		}
	}
}
