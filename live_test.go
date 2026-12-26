//go:build live

// Live integration tests against a real OPC XML-DA server. They only compile with the
// "live" build tag, so a plain `go test ./...` never touches the network and runs the
// complete offline suite instead. Run the offline suite first and the live tests only
// once it passes:
//
//	go test ./... && go test -tags live -run '^TestLive' -v .
//
// The server URL comes from OPC_URL (process environment or .env). Every test except
// TestLiveWrite is read-only; TestLiveWrite additionally requires GOPCXMLDA_LIVE_WRITE=1.
//
// The items the read-only tests use can be set per server (comma-separated lists):
//
//	OPC_READ_ITEMS       items for TestLiveRead and TestLiveWithoutLocaleID
//	OPC_BROWSE_ITEM      element (ItemName) TestLiveBrowse starts at
//	OPC_PROPERTY_ITEMS   items for TestLiveGetProperties
//	OPC_SUBSCRIBE_ITEMS  items for TestLiveSubscribe and
//	                     TestLivePolledRefreshWithoutHoldTime (sampled every 1000 ms)
//
// Unset variables fall back to the defaults below.
//
// TestLiveWrite never changes a value: it reads the item's current value and writes
// exactly that value back, in the item's own type, then reads again and compares.
//
//	OPC_WRITE_ITEM           item TestLiveWrite writes to
//	OPC_WRITE_EXPECT_REJECT  "1": the item is read-only and the server must reject the
//	                         write (a negative test for servers without a writable item
//	                         that is safe to use)
//	OPC_WRITE_SCALAR         "1": the item holds an array; write its first element back
//	                         as a scalar of the element type (e.g. xsd:unsignedInt), to
//	                         exercise scalar Writes on a server whose writable items are
//	                         all arrays
package gopcxmlda

import (
	"context"
	"errors"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joho/godotenv"
)

// liveWriteOptIn is the environment variable that must be set to "1" for TestLiveWrite
// to run. TestLiveWrite writes to a real item on the live server - even if only its
// current value - so it must never run as a side effect of running the live suite.
const liveWriteOptIn = "GOPCXMLDA_LIVE_WRITE"

// liveServer returns a Server for OPC_URL, loading .env if present. It skips the test
// (instead of failing with an opaque "unsupported protocol scheme" error) when no URL
// is configured.
func liveServer(t *testing.T, timeout time.Duration) *Server {
	t.Helper()
	// A missing .env is fine as long as OPC_URL is set in the environment; Load never
	// overrides variables that are already set.
	_ = godotenv.Load()
	raw := os.Getenv("OPC_URL")
	if raw == "" {
		t.Skip("OPC_URL is not set (neither in the environment nor in .env)")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("OPC_URL is not a valid URL: %v", err)
	}
	return &Server{Url: u, LocaleID: "en-US", Timeout: timeout}
}

// liveItems returns the items named in the comma-separated environment variable, or
// the defaults if it is unset or empty.
func liveItems(variable string, defaults ...string) []TItem {
	names := defaults
	if raw := strings.TrimSpace(os.Getenv(variable)); raw != "" {
		names = nil
		for _, name := range strings.Split(raw, ",") {
			if name = strings.TrimSpace(name); name != "" {
				names = append(names, name)
			}
		}
	}
	items := make([]TItem, len(names))
	for i, name := range names {
		items[i] = TItem{ItemName: name}
	}
	return items
}

// assertNoFailedItems fails the test for every item the server rejected. Without it, a
// server that flags items only by ResultID (no <Errors> element) would let a test pass
// although none of its items exist on that server.
func assertNoFailedItems(t *testing.T, results []ItemResult) {
	t.Helper()
	for _, r := range results {
		if r.Failed() {
			t.Errorf("item %s%s failed: %s %s", r.ItemPath, r.ItemName, r.ResultID, r.Text)
		}
	}
}

func TestLiveGetStatus(t *testing.T) {
	s := liveServer(t, 10*time.Second)
	var ClientRequestHandle string
	status, err := s.GetStatus(context.Background(), &ClientRequestHandle, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Status: %+v", status)
}

// liveReadItems returns the items of OPC_READ_ITEMS or the defaults.
func liveReadItems() []TItem {
	return liveItems("OPC_READ_ITEMS", "Loc/Wec/Plant1/P", "Loc/Wec/Plant1/Log/Wecstd/Rep/Val-1", "Loc/Wec/Plant1/Status/St")
}

func TestLiveRead(t *testing.T) {
	s := liveServer(t, 10*time.Second)
	items := liveReadItems()
	options := map[string]interface{}{
		"ReturnItemTime": true,
		"ReturnItemPath": true,
		"ReturnItemName": true,
	}
	var ClientRequestHandle string
	var ClientItemHandles []string
	r, err := s.Read(context.Background(), items, &ClientRequestHandle, &ClientItemHandles, "", options)
	if err != nil {
		t.Fatal(err)
	}
	assertNoFailedItems(t, r.ItemResults())
	t.Logf("Read: %+v", r)
}

// TestLiveWithoutLocaleID checks that the server answers requests that name no locale. An
// empty Server.LocaleID sends no LocaleID attribute at all, which the specification allows:
// the server then answers in its default locale.
func TestLiveWithoutLocaleID(t *testing.T) {
	s := liveServer(t, 10*time.Second)
	s.LocaleID = ""
	ctx := context.Background()

	var statusHandle string
	status, err := s.GetStatus(ctx, &statusHandle, "")
	if err != nil {
		t.Fatalf("GetStatus without a LocaleID: %v", err)
	}
	t.Logf("GetStatus without a LocaleID: ServerState %q, RevisedLocaleID %q",
		status.Response.Result.ServerState, status.Response.Result.RevisedLocaleID)

	items := liveReadItems()
	var readHandle string
	var itemHandles []string
	r, err := s.Read(ctx, items, &readHandle, &itemHandles, "", map[string]interface{}{"ReturnErrorText": true})
	if err != nil {
		t.Fatalf("Read without a LocaleID: %v", err)
	}
	assertNoFailedItems(t, r.ItemResults())
	if got := len(r.Response.ItemList.Items); got != len(items) {
		t.Errorf("Read without a LocaleID: expected %d items, got %d", len(items), got)
	}
	t.Logf("Read without a LocaleID: %d items, RevisedLocaleID %q", len(r.Response.ItemList.Items), r.Response.Result.RevisedLocaleID)
}

func TestLiveBrowse(t *testing.T) {
	s := liveServer(t, 10*time.Second)
	var ClientRequestHandle string
	// Browse addresses the starting element by ItemName; ItemPath stays empty, as in the
	// ItemName/ItemPath pairs the servers return for their elements.
	start := os.Getenv("OPC_BROWSE_ITEM")
	if start == "" {
		start = "Loc/Wec/Plant1"
	}
	r, err := s.Browse(context.Background(), "", &ClientRequestHandle, "", TBrowseOptions{
		ItemName:             start,
		ReturnAllProperties:  true,
		ReturnPropertyValues: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Response.Elements) == 0 {
		t.Errorf("expected Browse of %q to return elements", start)
	}
	t.Logf("Browse: %+v", r)
}

func TestLiveGetProperties(t *testing.T) {
	s := liveServer(t, 10*time.Second)
	var ClientRequestHandle string
	items := liveItems("OPC_PROPERTY_ITEMS", "Loc/Wec/Plant1/Log/Wecstd/Rep/Val-1", "Loc/LocNo")
	p, err := s.GetProperties(context.Background(), items, TPropertyOptions{
		ReturnAllProperties:  true,
		ReturnPropertyValues: true,
		ReturnErrorText:      true,
	}, &ClientRequestHandle, "")
	if err != nil {
		t.Fatal(err)
	}
	assertNoFailedItems(t, p.ItemResults())
	t.Logf("GetProperties: %+v", p)
}

// liveSubscribeItems returns the items of OPC_SUBSCRIBE_ITEMS, sampled every 1000 ms, or
// the defaults.
func liveSubscribeItems() []TItem {
	items := []TItem{
		{ItemName: "Loc/Wec/Plant1/Vane", EnableBuffering: true, RequestedSamplingRate: 3000},
		{ItemName: "Loc/Wec/Plant1/P", EnableBuffering: true, RequestedSamplingRate: 1000},
		{ItemName: "Loc/Wec/Plant1/Vwind", EnableBuffering: false, RequestedSamplingRate: 5000},
	}
	if os.Getenv("OPC_SUBSCRIBE_ITEMS") != "" {
		items = liveItems("OPC_SUBSCRIBE_ITEMS")
		for i := range items {
			items[i].RequestedSamplingRate = 1000
		}
	}
	return items
}

// TestLiveSubscribe subscribes, polls a few refreshes and cancels. Subscribing only
// creates server-side subscription state; no process value is written.
func TestLiveSubscribe(t *testing.T) {
	s := liveServer(t, 30*time.Second)
	ctx := context.Background()
	items := liveSubscribeItems()
	options := map[string]interface{}{
		"ReturnItemTime": true,
		"ReturnItemPath": true,
		"ReturnItemName": true,
	}
	var ClientRequestHandle string
	var ClientItemHandles []string
	for _, item := range items {
		ClientItemHandles = append(ClientItemHandles, item.ItemName)
	}
	const SubscriptionPingRate = uint(2000)

	response, err := s.Subscribe(ctx, items, &ClientRequestHandle, &ClientItemHandles, "", true, SubscriptionPingRate, options)
	handle := response.Response.ServerSubHandle
	// Cancel the subscription whenever the server created one - also when a later step
	// fails - so a failed run doesn't leave a dangling subscription on the server.
	canceled := false
	if handle != "" {
		t.Cleanup(func() {
			if canceled {
				return
			}
			var crh string
			if _, err := s.SubscriptionCancel(ctx, handle, "", &crh); err != nil {
				t.Logf("cleanup: canceling subscription %s failed: %v", handle, err)
			}
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	assertNoFailedItems(t, response.ItemResults())
	if handle == "" {
		t.Fatal("the server created no subscription (no ServerSubHandle)")
	}
	t.Logf("Subscription started. SubscriptionResponse: %+v", response)

	optionsPolledRefresh := map[string]interface{}{
		"ReturnErrorText": true,
		"ReturnItemTime":  true,
	}
	serverTime := TServerTime{ServerTime: response.Response.Result.ReplyTime}
	for i := 0; i < 6; i++ {
		var crh string
		refresh, err := s.SubscriptionPolledRefresh(ctx, handle, SubscriptionPingRate, "", &crh,
			optionsPolledRefresh, serverTime)
		if err != nil {
			t.Fatalf("polled refresh %d: %v", i+1, err)
		}
		t.Logf("Polled refresh %d successful. RefreshResponse: %+v", i+1, refresh)
		serverTime = TServerTime{ServerTime: refresh.Response.Result.ReplyTime}
	}
	time.Sleep(time.Duration(SubscriptionPingRate) * time.Millisecond)

	var ClientRequestHandle2 string
	ok, err := s.SubscriptionCancel(ctx, handle, "", &ClientRequestHandle2)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("Subscription not canceled")
	}
	canceled = true
	t.Log("Subscription started, refreshed and canceled successfully")
}

// TestLivePolledRefreshWithoutHoldTime checks that the server answers a polled refresh that
// carries no HoldTime, which is what the zero TServerTime{} sends. The specification says
// the server then ignores WaitTime, so it should answer at once. How long each answer took
// is logged and not asserted: it is the server's behaviour, not the library's.
func TestLivePolledRefreshWithoutHoldTime(t *testing.T) {
	s := liveServer(t, 30*time.Second)
	ctx := context.Background()
	var subscribeHandle string
	var itemHandles []string
	sub, err := s.Subscribe(ctx, liveSubscribeItems(), &subscribeHandle, &itemHandles, "", true, 2000, nil)
	handle := sub.Response.ServerSubHandle
	// Cancel whatever the server created, also if a later step fails.
	if handle != "" {
		t.Cleanup(func() {
			var crh string
			if ok, err := s.SubscriptionCancel(ctx, handle, "", &crh); err != nil || !ok {
				t.Errorf("canceling subscription %s: canceled %v, %v", handle, ok, err)
			}
		})
	}
	if err != nil {
		t.Fatal(err)
	}
	assertNoFailedItems(t, sub.ItemResults())
	if handle == "" {
		t.Fatal("the server created no subscription (no ServerSubHandle)")
	}

	for i := 1; i <= 3; i++ {
		var crh string
		start := time.Now()
		refresh, err := s.SubscriptionPolledRefresh(ctx, handle, 2000, "", &crh, nil, TServerTime{})
		if err != nil {
			t.Fatalf("polled refresh %d without a HoldTime: %v", i, err)
		}
		t.Logf("polled refresh %d without a HoldTime: answered after %s with %d items",
			i, time.Since(start).Round(time.Millisecond), len(refresh.Response.ItemList.Items))
	}
}

// TestLiveWrite writes an item's current value back to it and checks the value is
// unchanged afterwards, so a run never alters the plant. It is skipped unless
// GOPCXMLDA_LIVE_WRITE=1 is set in the process environment.
//
// With OPC_WRITE_EXPECT_REJECT=1 the item is expected to be read-only: the server must
// reject the write for the item (e.g. E_READONLY) - which still exercises the whole
// Write request/response path on servers that offer no safe writable item.
func TestLiveWrite(t *testing.T) {
	// Checked before liveServer() loads .env on purpose: only the real process
	// environment can enable the write, so it can't be switched on permanently via .env.
	if os.Getenv(liveWriteOptIn) != "1" {
		t.Skipf("writes to a live item; set %s=1 to run it", liveWriteOptIn)
	}
	s := liveServer(t, 10*time.Second)
	ctx := context.Background()
	itemName := os.Getenv("OPC_WRITE_ITEM")
	if itemName == "" {
		itemName = "Loc/Wec/Plant1/Ctrl/SessionRequest"
	}
	expectReject := os.Getenv("OPC_WRITE_EXPECT_REJECT") == "1"

	readValue := func(when string) TValue {
		t.Helper()
		var crh string
		var cih []string
		r, err := s.Read(ctx, []TItem{{ItemName: itemName}}, &crh, &cih, "", map[string]interface{}{"ReturnErrorText": true})
		if err != nil {
			t.Fatalf("reading %s %s: %v", itemName, when, err)
		}
		assertNoFailedItems(t, r.ItemResults())
		if len(r.Response.ItemList.Items) != 1 || r.Response.ItemList.Items[0].Value.Value == nil {
			t.Fatalf("reading %s %s: the server returned no value, so there is nothing to write back", itemName, when)
		}
		return r.Response.ItemList.Items[0].Value
	}

	before := readValue("before the write")
	t.Logf("current value of %s: %s %v", itemName, before.Type, before.Value)

	// Writing the value back with its Type set sends it in the item's own type (e.g.
	// ArrayOfUnsignedInt), not in a type inferred from the Go value. Only the elements of an
	// ArrayOfAnyType are sent in inferred types.
	value := TValue{Type: before.Type, Value: before.Value}
	if os.Getenv("OPC_WRITE_SCALAR") == "1" {
		elements, ok := before.Value.([]interface{})
		if !ok || len(elements) == 0 || !strings.HasPrefix(before.Type, "ArrayOf") {
			t.Fatalf("OPC_WRITE_SCALAR needs an array item with at least one element, %s is %s %v",
				itemName, before.Type, before.Value)
		}
		elementType := strings.TrimPrefix(before.Type, "ArrayOf") // "UnsignedInt"
		value = TValue{Type: strings.ToLower(elementType[:1]) + elementType[1:], Value: elements[0]}
	}
	t.Logf("writing %s %v to %s", value.Type, value.Value, itemName)
	items := []TItem{{ItemName: itemName, Value: value}}
	options := map[string]interface{}{
		"ReturnErrorText": true,
		"ReturnItemName":  true,
		"ReturnItemPath":  true,
	}
	var ClientRequestHandle string
	var ClientItemHandles []string
	w, err := s.Write(ctx, items, &ClientRequestHandle, &ClientItemHandles, "", options)
	var fault *SoapFaultError
	if errors.As(err, &fault) {
		t.Fatalf("the server rejected the whole Write request (not just the item): %v", err)
	}

	if expectReject {
		rejected := false
		for _, r := range w.ItemResults() {
			if r.Failed() {
				rejected = true
				t.Logf("write rejected as expected: %s %s", r.ResultID, r.Text)
			}
		}
		if !rejected {
			t.Errorf("expected the server to reject the write to the read-only item %s, it accepted it (err: %v)", itemName, err)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		assertNoFailedItems(t, w.ItemResults())
		t.Logf("Write: %+v", w)
	}

	after := readValue("after the write")
	if !reflect.DeepEqual(after.Value, before.Value) {
		t.Errorf("value of %s changed: before %v, after %v", itemName, before.Value, after.Value)
	}
}
