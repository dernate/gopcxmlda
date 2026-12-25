# gopcxmlda
An Implementation of the OPC-XML-DA Protocol in Go. See [https://www.opcconnect.com/xml.php#xmlspec](https://www.opcconnect.com/xml.php#xmlspec) or [here in the repository](https://github.com/dernate/gopcxmlda/blob/master/docs/OPCDataAccessXMLSpecification.pdf)

## Status
The basic functions of the OPC-XML-DA protocol are implemented in gopcxmlda. The project is therefore in maintenance or "bug-fix" status. No new functions are planned.

Supported OPC-XML-DA Methods:
- [x] GetStatus
- [x] Browse
- [x] Read
- [x] Write
- [x] Subscribe
- [x] GetProperties


## Usage

### Basic Procedure
Basic usage is as follows:

```go
package main
import (
    "net/url"
    "time"

    "github.com/dernate/gopcxmlda"
)

func main() {
	_url, _ := url.Parse("http://your.opc-xml-da.server")
	s := gopcxmlda.Server{
		Url:      _url,
		LocaleID: "en-US",
		Timeout:  10 * time.Second,
	}
}
```

### HTTP Content-Type
OPC XML-DA 1.0 is built on SOAP 1.1, so every request is sent with
`Content-Type: text/xml; charset=utf-8` (`gopcxmlda.DefaultContentType`) and the
operation's quoted `SOAPAction` header, as defined in the specification's WSDL.

If a server insists on a different media type, override it per server:

```go
s := gopcxmlda.Server{
    Url:         _url,
    LocaleID:    "en-US",
    Timeout:     10 * time.Second,
    ContentType: "application/soap+xml", // the value sent by versions before v1.3.0
}
```

### GetStatus
```go
var ClientRequestHandle string
status, err := s.GetStatus(context.Background(), ClientRequestHandle, "ns1")
```

### Browse
```go
options := TBrowseOptions{}
var ClientRequestHandle string
browseResponse, err := s.Browse(context.Background(), "my/OPC/path", ClientRequestHandle, "ns1", options)
```

### Read
```go
items := []TItem{
    {
        ItemName: "my/OPC/path",
    },
    {
        ItemName: "my/OPC/path2",
    },
}
options := map[string]string{
    "ReturnItemTime": true,
	"ReturnItemPath": true,
}
var ClientRequestHandle string
var ClientItemHandles []string
readResponse, err := s.Read(context.Background(), items, ClientRequestHandle, ClientItemHandles, "ns1", options)
```

A `RequestDeadline` option may be passed as a `time.Time`; it is sent as an
`xsd:dateTime` in UTC.

An item's `Value.Value` is `nil` if the server returned no value for it or a null value
(`xsi:nil="true"`), e.g. for a write-only item. Check for `nil` before using a type
assertion that panics. The same applies to the values returned by `Subscribe`,
`SubscriptionPolledRefresh`, `Browse` and `GetProperties`.

#### Data freshness (MaxAge)
A server may answer a `Read` from its cache. `MaxAge` is the mechanism the specification
provides to bound how stale that value may be: a maximum age in milliseconds, where `0`
requests the most accurate data available (a device read).

Set it per item, or for the whole item list via the `"MaxAge"` option key. An item's own
value overrides the list-level one:

```go
items := []TItem{
    {
        ItemName: "my/OPC/path",
        MaxAge:   gopcxmlda.MaxAgeDevice(), // never accept a cached value
    },
    {
        ItemName: "my/OPC/path2",
        MaxAge:   gopcxmlda.MaxAgeMillis(500), // a cached value up to 500 ms old is fine
    },
    {
        ItemName: "my/OPC/path3", // no MaxAge: falls back to the list-level value below
    },
}
options := map[string]interface{}{
    "ReturnItemTime": true,
    "MaxAge":         1000,
}
```

Omitting `MaxAge` at both levels means the same as `0` per the specification, but leaves
it to the server to actually implement that default.

### Write
```go
items := []TItem{
    {
        ItemName: "my/OPC/path",
        Value: TValue{
            Value: 123,
        },
    },
}
options := map[string]string{}
var ClientRequestHandle string
var ClientItemHandles []string
writeResponse, err := s.Write(context.Background(), items, ClientRequestHandle, ClientItemHandles, "ns1", options)
```

If the server addresses items by path and name, set `ItemPath` as well; like `Read`,
`Write` sends it along with `ItemName`.

`Value.Value` must not be `nil`, even if `Value.Type` is set: `Write` then returns an
error without contacting the server. Keep this in mind when writing back values from a
`Read`, which are `nil` for null values.

Without a `Value.Type`, `Write` infers the type from the Go type of `Value.Value` (e.g.
`int` for an `int`, `ArrayOfDouble` for a `[]float64`). Set `Value.Type` to force another
one: `TValue{Type: "ArrayOfDecimal", Value: []float64{1.5}}` is sent as an array of
`decimal` elements. A value returned by `Read` is written back in its own type if its
`Type` is kept. Infinities and NaN can be written as `float` or `double`, but are an error
for `decimal`, which has no such values. A `time.Time` is sent as `dateTime`, or with
`Type: "date"` or `Type: "time"` as only its date or time of day, each with its zone.

`Write` does not check that the Go type matches a set `Value.Type`, but it returns an error
without contacting the server if the value can't be sent as that type at all: a pointer,
map, struct, channel or function (unless it is a `time.Time` or has its own text form, like
a `*big.Int`), a slice for a type other than `ArrayOf...` (except a `[]byte` for
`base64Binary`), or a single value for an `ArrayOf...` type.

To write values of different types as one array, set `Type: "ArrayOfAnyType"` with a
`[]interface{}`. Each element is sent in the type inferred from its Go type; an element
may be a slice itself, a nested `[]interface{}` is sent as a nested `ArrayOfAnyType`.

### Subscribe
```go
items := []TItem{
    {
        ItemName: "my/OPC/path",
    },
}
options := map[string]string{
    "ReturnItemTime": true,
    "ReturnItemPath": true,
    "ReturnItemName": true,
}
var ClientRequestHandle string
var ClientItemHandles []string
SubscriptionPingRate := 5000
subscribeResponse, err := s.Subscribe(context.Background(), items, ClientRequestHandle, ClientItemHandles, "ns1", true, SubscriptionPingRate, false, options)
// for the SubscriptionPolledRefresh and SubscriptionCancel functionality see TestLiveSubscribe in live_test.go
```

`Subscribe` and `SubscriptionPolledRefresh` send `Server.LocaleID` in the request's
`Options`, so that texts come in that language. A `"LocaleID"` key in the options map
takes precedence.

`Subscribe` returns an error without contacting the server if the subscription ping rate
or an item's `RequestedSamplingRate` exceeds `math.MaxInt32`, or if an item's `DeadBand`
is not between 0 and 100 (percent).

### GetProperties
```go
items := []TItem{
    {
        ItemName: "my/OPC/path",
    },
}
propertyOptions := TPropertyOptions{
    ReturnAllProperties:  true,
    ReturnPropertyValues: true,
    ReturnErrorText:      true,
}
var ClientRequestHandle string
properties, err := s.GetProperties(context.Background(), items, propertyOptions, &ClientRequestHandle, "ns1")
```

To request single properties instead of all of them, list their standard names unprefixed
in `TPropertyOptions.PropertyNames`, e.g. `[]string{"accessRights", "euType"}`.
## Testing

The test suite has two stages. The offline stage runs first; start the live stage only
once it passes.

```sh
# 1. Offline: no network access. Replays recorded-shape server responses
#    (testdata/responses) through every public method, plus payload, value-decoding,
#    error-path and fuzz tests.
go test -race ./...

# 2. Live, read-only: needs a reachable server in OPC_URL (environment or .env).
go test ./... && go test -tags live -run '^TestLive' -v .
```

The items the live tests use differ per server and can be set in the environment or
`.env` (comma-separated; unset variables fall back to built-in defaults):

| Variable | Used by |
|---|---|
| `OPC_URL` | all live tests (required; the tests are skipped without it) |
| `OPC_READ_ITEMS` | `TestLiveRead` |
| `OPC_BROWSE_ITEM` | `TestLiveBrowse` (ItemName of the starting element) |
| `OPC_PROPERTY_ITEMS` | `TestLiveGetProperties` |
| `OPC_SUBSCRIBE_ITEMS` | `TestLiveSubscribe` |
| `OPC_WRITE_ITEM` | `TestLiveWrite` |
| `OPC_WRITE_EXPECT_REJECT` | `TestLiveWrite`: `1` if `OPC_WRITE_ITEM` is read-only and the server must reject the write |

A live test fails if the server rejects any of its items, so choose items that exist
on the server under test.

The live tests only compile with the `live` build tag, so a plain `go test ./...`
never contacts a server. They only read, with one exception: `TestLiveWrite` writes to a
real item and is skipped unless `GOPCXMLDA_LIVE_WRITE=1` is set in the process
environment. Setting it in `.env` has no effect. Even then it never changes a value: it
reads the item's current value, writes exactly that value back in the item's own type,
and reads again to check that nothing changed.

`go test -fuzz=FuzzValueUnmarshalXML` searches for inputs that make value decoding
panic, beyond the seed corpus that runs with every `go test`.
