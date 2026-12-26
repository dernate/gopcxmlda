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

### Redirects
Redirects are not followed: if the server answers with one, the call returns an error that
names the target, so that you can set `Url` to it (e.g. from `http` to `https`). If you set
`Server.Client` yourself, it is used as it is. The default of `net/http` follows redirects:
on 307 and 308 it sends the whole request to the new address, on 301, 302 and 303 only a
`GET` without a body, so that a `Write` is not executed but can still look answered. Set
`CheckRedirect` to prevent that:

```go
s := gopcxmlda.Server{
    Url:      _url,
    LocaleID: "en-US",
    Client: &http.Client{
        Timeout: 10 * time.Second,
        CheckRedirect: func(*http.Request, []*http.Request) error {
            return http.ErrUseLastResponse
        },
    },
}
```

Only 301, 302, 303, 307 and 308 count as redirects. Any other 3xx status (300, 304, 305,
306, ...) is treated like every status other than 200: the call returns an error, along
with whatever the body decodes to.

### Response size
A response may have at most 8 MiB (`gopcxmlda.DefaultMaxResponseBytes`), counted after
decompression. A larger one is an error, and nothing of it is decoded. Set
`Server.MaxResponseBytes` to change the limit, e.g. for very large `Browse` results. To
detect the error, use `errors.As` with an `*http.MaxBytesError`.

The limit bounds the bytes read, not the memory used, which is a multiple of the response
size. Rough factors, measured with responses of 1 to 4 MiB:

| Response | Peak while decoding | Decoded result |
|---|---|---|
| ordinary `Read` | 5 times | 2 times |
| made of empty `<Items/>` elements (the worst found) | 75 to 100 times | 30 times |

So at the default limit a hostile response can still demand close to 1 GB. If the process
has to stay within a memory budget, set `MaxResponseBytes` to about a hundredth of it.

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

## Security
- **Transport:** requests are sent to `Server.Url` as it is. Over plain `http`, anyone on
  the network path can read and alter requests and responses, including written values.
  Use `https` where the server offers it.
- **Redirects:** the HTTP client that the library creates doesn't follow them, see
  [Redirects](#redirects).
- **Responses:** limited in size (`Server.MaxResponseBytes`, see
  [Response size](#response-size)), and a value may nest at most 64 levels deep. A
  response beyond either limit is discarded with an error. The size limit doesn't bound the
  memory used: at the default, a hostile response can still demand close to 1 GB. Set a
  lower limit if the process has a memory budget.
- **Returned items:** a response can't set the fields of a `TItem` that only requests use
  (`MaxAge`, `RequestedSamplingRate`, `EnableBuffering`, `DeadBand`), so a returned item
  that you send again carries none that the server chose.
- **Log entries:** errors are also written to the standard `log`. Each is a single line of
  limited length, in which control characters are shown as escapes such as `\n`; the
  returned error keeps the text as it was sent.
- **Your own `Server.Client`:** it brings its own redirect policy, TLS configuration and
  timeouts. The library changes none of them, and `Server.Timeout` has no effect on it.
  The limits on responses still apply.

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
