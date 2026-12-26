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
- [x] SubscriptionPolledRefresh
- [x] SubscriptionCancel
- [x] GetProperties


## Usage

### Basic Procedure
Basic usage is as follows:

```go
package main

import (
    "context"
    "fmt"
    "log"
    "net/url"
    "time"

    "github.com/dernate/gopcxmlda"
)

func main() {
    _url, err := url.Parse("http://your.opc-xml-da.server")
    if err != nil {
        log.Fatal(err)
    }
    s := gopcxmlda.Server{
        Url:      _url,
        LocaleID: "en-US",
        Timeout:  10 * time.Second,
    }

    var clientRequestHandle string // filled in if empty
    status, err := s.GetStatus(context.Background(), &clientRequestHandle, "ns1")
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(status.Response.Result.ServerState)
}
```

The snippets below use the `s` of this example.

### HTTP Content-Type
OPC XML-DA 1.0 is built on SOAP 1.1, so every request is sent with
`Content-Type: text/xml; charset=utf-8` (`gopcxmlda.DefaultContentType`) and the
operation's quoted `SOAPAction` header, as defined in the specification's WSDL.

If a server insists on a different media type, override it per server:

```go
s.ContentType = "application/soap+xml" // the value sent by versions before v1.3.0
```

### Redirects
Redirects are not followed: if the server answers with one, the call returns an error that
names the target, so that you can set `Url` to it (e.g. from `http` to `https`). If you set
`Server.Client` yourself, it is used as it is. The default of `net/http` follows redirects:
on 307 and 308 it sends the whole request to the new address, on 301, 302 and 303 only a
`GET` without a body, so that a `Write` is not executed but can still look answered. Set
`CheckRedirect` to prevent that:

```go
s.Client = &http.Client{
    Timeout: 10 * time.Second,
    CheckRedirect: func(*http.Request, []*http.Request) error {
        return http.ErrUseLastResponse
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
var clientRequestHandle string
status, err := s.GetStatus(context.Background(), &clientRequestHandle, "ns1")
if err != nil {
    log.Fatal(err)
}
fmt.Println(status.Response.Status.ProductVersion)
```

### Browse
One call returns one level. The starting element is given by its `ItemPath` (the second
argument) and its `ItemName` (`TBrowseOptions.ItemName`); leave both empty for the top
level. To browse below a returned element, pass its `ItemPath` and `ItemName` on unchanged.

```go
options := gopcxmlda.TBrowseOptions{ItemName: "my/OPC/branch"} // itemPath stays empty
var clientRequestHandle string
for {
    browseResponse, err := s.Browse(context.Background(), "", &clientRequestHandle, "ns1", options)
    if err != nil {
        log.Fatal(err)
    }
    for _, element := range browseResponse.Response.Elements {
        fmt.Println(element.Name, element.ItemPath, element.ItemName)
    }
    // A truncated result is continued with the same arguments.
    options.ContinuationPoint = browseResponse.Response.ContinuationPoint
    if options.ContinuationPoint == "" {
        break
    }
}
```

### Read
```go
items := []gopcxmlda.TItem{
    {
        ItemName: "my/OPC/path",
    },
    {
        ItemName: "my/OPC/path2",
    },
}
options := map[string]interface{}{
    "ReturnItemTime": true,
    "ReturnItemPath": true,
}
var clientRequestHandle string
var clientItemHandles []string
readResponse, err := s.Read(context.Background(), items, &clientRequestHandle, &clientItemHandles, "ns1", options)
if err != nil {
    log.Fatal(err)
}
for _, item := range readResponse.Response.ItemList.Items {
    fmt.Println(item.ClientItemHandle, item.Value.Value)
}
```

An item's `Value.Value` is `nil` if the server returned no value for it or a null value
(`xsi:nil="true"`), e.g. for a write-only item. Check for `nil` before using a type
assertion that panics. The same applies to the values returned by `Subscribe`,
`SubscriptionPolledRefresh`, `Browse` and `GetProperties`.

#### Request options
The options map of `Read`, `Write`, `Subscribe` and `SubscriptionPolledRefresh` is sent
verbatim, without validation, as attributes of the request's `<Options>` element (except
`Read`'s `"MaxAge"`, see below). The attributes the specification defines there are
`ReturnErrorText`, `ReturnDiagnosticInfo`, `ReturnItemTime`, `ReturnItemPath`,
`ReturnItemName`, `RequestDeadline`, `ClientRequestHandle` and `LocaleID`; names are
case-sensitive. Other keys, e.g. `WaitTime` or `ReturnValuesOnReply`, do not set the
request attribute of that name. The `ClientRequestHandle` argument replaces a key of that
name, and `Read` and `Write` also replace a `"LocaleID"` key with `Server.LocaleID`.

A `RequestDeadline` may be passed as a `time.Time`; it is sent as an
`xsd:dateTime` in UTC.

#### Data freshness (MaxAge)
A server may answer a `Read` from its cache. `MaxAge` is the mechanism the specification
provides to bound how stale that value may be: a maximum age in milliseconds, where `0`
requests the most accurate data available (a device read).

Set it per item, or for the whole item list via the `"MaxAge"` option key. An item's own
value overrides the list-level one:

```go
items := []gopcxmlda.TItem{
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
var clientRequestHandle string
var clientItemHandles []string
readResponse, err := s.Read(context.Background(), items, &clientRequestHandle, &clientItemHandles, "ns1", options)
if err != nil {
    log.Fatal(err)
}
fmt.Println(readResponse.ItemResults())
```

Omitting `MaxAge` at both levels means the same as `0` per the specification, but leaves
it to the server to actually implement that default.

### Write
```go
items := []gopcxmlda.TItem{
    {
        ItemName: "my/OPC/path",
        Value: gopcxmlda.TValue{
            Value: 123,
        },
    },
}
var clientRequestHandle string
var clientItemHandles []string
writeResponse, err := s.Write(context.Background(), items, &clientRequestHandle, &clientItemHandles, "ns1", nil)
if err != nil {
    log.Fatal(err)
}
fmt.Println(writeResponse.ItemResults())
```

Of each item, `Write` sends `ItemPath`, `ItemName` and `Value`, together with its client
item handle; set `ItemPath` as well if the server addresses items by path and name.
`Quality`, `Timestamp` and `ValueTypeQualifier` set in a `TItem` are not sent.
`ReturnValuesOnReply` is always sent as true.

`Value.Value` must not be `nil`, even if `Value.Type` is set: `Write` then returns an
error without contacting the server. Keep this in mind when writing back values from a
`Read`, which are `nil` for null values.

Without a `Value.Type`, `Write` infers the type from the Go type of `Value.Value` (e.g.
`int` for an `int`, `ArrayOfDouble` for a `[]float64`). Set `Value.Type` to force another
one: `TValue{Type: "ArrayOfDecimal", Value: []float64{1.5}}` is sent as an array of
`decimal` elements. A value returned by `Read` is written back in its own type if its
`Type` is kept, except for the elements of an `ArrayOfAnyType`: only their Go values are
kept, so a `byte` element is written as `short`, `unsignedByte` as `unsignedShort`,
`unsignedInt` as `unsignedLong`, `decimal` as `double`, `date` and `time` as `dateTime`,
`duration` and `QName` as `string`, and a nested array as a nested `ArrayOfAnyType`; a
null element makes `Write` return an error. Infinities and NaN can be written as `float`
or `double`, but are an error for `decimal`, which has no such values. A `float32` or
`float64` is sent as `decimal` in fixed-point notation; any other value has to come out as
a plain decimal number by itself, so the string `"1e6"`, a `*big.Rat` of 1/4 or a named
float type holding 1e6 is an error too. A string may omit the digits before
or after the point (`".5"`, `"5."`) and have surrounding whitespace; it is sent as given. A `time.Time` is sent as
`dateTime`, or with `Type: "date"` or `Type: "time"` as only its date or time of day, each
with its zone.

`Write` does not check that the Go type matches a set `Value.Type`, but it returns an error
without contacting the server if the value can't be sent as that type at all: a pointer,
map, struct, channel or function (unless it is a `time.Time` or has its own text form, like
a `*big.Int`), a slice for a type other than `ArrayOf...` (except a `[]byte` for
`base64Binary`), or a single value for an `ArrayOf...` type. Own text forms count for single
values only: array elements must be of the basic Go types or `time.Time`, not named types (a
`[]*big.Int` as `ArrayOfDecimal` fails with "unknown type"; in an `ArrayOfAnyType` an element
may also be a slice), and a slice type with a `String` method, such as `net.IP`, counts as a
slice, so it is rejected for a scalar type.

To write values of different types as one array, set `Type: "ArrayOfAnyType"` with a
`[]interface{}`. Each element is sent in the type inferred from its Go type; an element
may be a slice itself, a nested `[]interface{}` is sent as a nested `ArrayOfAnyType`.

### Subscribe
```go
items := []gopcxmlda.TItem{
    {
        ItemName:              "my/OPC/path",
        RequestedSamplingRate: 1000, // milliseconds
    },
}
options := map[string]interface{}{
    "ReturnItemTime": true,
    "ReturnItemPath": true,
    "ReturnItemName": true,
}
var clientRequestHandle string
var clientItemHandles []string
subscriptionPingRate := uint(5000) // milliseconds
subscribeResponse, err := s.Subscribe(context.Background(), items, &clientRequestHandle, &clientItemHandles, "ns1", true, subscriptionPingRate, options)
if err != nil {
    log.Fatal(err)
}
if subscribeResponse.Response.ServerSubHandle == "" {
    log.Fatal("no subscription was created: ", subscribeResponse.ItemResults())
}
```

Each item's `DeadBand`, `RequestedSamplingRate` and `EnableBuffering` are always sent, so a
`RequestedSamplingRate` left at 0 requests the fastest practical rate, not the server's
default. If the server rejects all items, `ServerSubHandle` is empty, and `err` is `nil`
unless the response has `<Errors>` (see [Errors](#errors)).

`Subscribe` and `SubscriptionPolledRefresh` send `Server.LocaleID` in the request's
`Options`, so that texts come in that language. A `"LocaleID"` key in the options map
takes precedence.

`Subscribe` returns an error without contacting the server if the subscription ping rate
or an item's `RequestedSamplingRate` exceeds `math.MaxInt32`, or if an item's `DeadBand`
is not between 0 and 100 (percent).

### SubscriptionPolledRefresh and SubscriptionCancel
```go
// subscribeResponse is the response of Subscribe above.
serverSubHandle := subscribeResponse.Response.ServerSubHandle
serverTime := gopcxmlda.TServerTime{ServerTime: subscribeResponse.Response.Result.ReplyTime}
var pollRequestHandle string
for i := 0; i < 10; i++ {
    // The server holds the request until serverTime + 1000 ms.
    refresh, err := s.SubscriptionPolledRefresh(context.Background(), serverSubHandle, 1000, "ns1", &pollRequestHandle, nil, serverTime)
    if err != nil {
        log.Fatal(err)
    }
    for _, item := range refresh.Response.ItemList.Items {
        fmt.Println(item.ClientItemHandle, item.Value.Value)
    }
    serverTime.ServerTime = refresh.Response.Result.ReplyTime
}

var cancelRequestHandle string
if _, err := s.SubscriptionCancel(context.Background(), serverSubHandle, "ns1", &cancelRequestHandle); err != nil {
    log.Fatal(err)
}
```

The third argument of `SubscriptionPolledRefresh` is a hold offset in milliseconds, not the
ping rate of `Subscribe`: it is added to `TServerTime.ServerTime` (or, with
`UseClientTime`, to the client's clock) to form the absolute `HoldTime`. Use the
`ReplyTime` of the previous response; a zero `TServerTime{}` yields a time long past, so
the server does not hold the request. `WaitTime` is always 500 ms and `ReturnAllItems`
false. The HTTP timeout (`Server.Timeout`, default 10 s, applied when the client is first
created) must be longer than the hold offset plus 500 ms plus the network round trip.

### GetProperties
```go
items := []gopcxmlda.TItem{
    {
        ItemName: "my/OPC/path",
    },
}
propertyOptions := gopcxmlda.TPropertyOptions{
    ReturnAllProperties:  true,
    ReturnPropertyValues: true,
    ReturnErrorText:      true,
}
var clientRequestHandle string
properties, err := s.GetProperties(context.Background(), items, propertyOptions, &clientRequestHandle, "ns1")
if err != nil {
    log.Fatal(err)
}
for _, list := range properties.Response.PropertyList {
    for _, property := range list.Properties {
        fmt.Println(list.ItemName, property.Name, property.Value.Value)
    }
}
```

To request single properties instead of all of them, list their standard names unprefixed
in `TPropertyOptions.PropertyNames`, e.g. `[]string{"accessRights", "euType"}`.
A returned `TProperties.Name` carries whatever prefix the server chose
(`ns1:accessRights` or `accessRights`), so compare the local name.

### Errors
A SOAP fault is returned as `*SoapFaultError`. Currently, `*OpcResponseError` is returned
whenever the response has an `<Errors>` element with an ID; the response is returned as
well. That includes success codes such as `S_CLAMP`, `S_UNSUPPORTEDRATE` or
`S_DATAQUEUEOVERFLOW`, with which the response is usable: `ItemResult.Failed()` tells error
codes from success codes. Conversely, a `ResultID` on an item without an `<Errors>` element
(e.g. with `ReturnErrorText` false, as `Browse` and `GetProperties` send unless it is set)
produces no error, so check `ItemResults()` of the response.

A lost subscription shows up as `*InvalidServerSubHandlesError` or as a SOAP fault with
`E_NOSUBSCRIPTION`.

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
  limited length, in which control characters are shown as escapes such as `\n`. The text
  of the returned error contains them unescaped.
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
reads the item's current value, writes exactly that value back in the item's own type
(the element types of an `ArrayOfAnyType` can differ, see [Write](#write)), and reads again
to check that nothing changed.

`go test -fuzz=FuzzValueUnmarshalXML` searches for inputs that make value decoding
panic, beyond the seed corpus that runs with every `go test`.
