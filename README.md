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

### Versions and support
Only the latest release gets fixes, including security fixes; older release lines are not
patched. Please report security problems privately, through "Report a vulnerability" in the
[Security tab](https://github.com/dernate/gopcxmlda/security) of the repository on GitHub, not
in a public issue.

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

### Text in requests
Everything is sent as XML, so all text you pass (item names and paths, handles, locale,
option values, Browse filters and continuation point, property names, namespace and written
values) has to be valid UTF-8 and may only contain characters XML 1.0 can carry: tab, LF,
CR and everything from U+0020 on except surrogates, U+FFFE and U+FFFF. Otherwise the method
returns an error and sends nothing, instead of sending U+FFFD in place of the character. A
string with arbitrary bytes can be written as `[]byte`, which is sent as `base64Binary`.

The `namespace` argument of the methods is the prefix that the request gives the OPC XML-DA
namespace (`ns0` if it is empty). It has to be an XML name without a colon, and none of
`SOAP-ENV`, `SOAP-ENC`, `xsi`, `xsd`, `xml` and `xmlns`, which are bound to other namespaces;
otherwise the method returns an error and sends nothing.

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
with the result if the body holds a usable response.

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
// All locales and interface versions the server lists.
fmt.Println(status.Response.Status.SupportedLocaleIDList)
fmt.Println(status.Response.Status.SupportedInterfaceVersionList)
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
    var opcErr *gopcxmlda.OpcResponseError
    if errors.As(err, &opcErr) {
        log.Print(err) // see Errors; the response is usable
    } else if err != nil {
        log.Fatal(err)
    }
    for _, element := range browseResponse.Response.Elements {
        fmt.Println(element.Name, element.ItemPath, element.ItemName)
    }
    // A truncated result is continued with the same arguments.
    options.ContinuationPoint = browseResponse.Response.ContinuationPoint
    if options.ContinuationPoint == "" {
        if more := browseResponse.Response.MoreElements; more == "true" || more == "1" {
            log.Print("elements are missing, and the browse can't be continued")
        }
        break
    }
}
```

`Browse` returns an error without contacting the server if `BrowseFilter` is not `"all"`,
`"branch"`, `"item"` (case-sensitive) or empty, which leaves it to the server's default,
`"all"`, or if `MaxElementsReturned` is negative or exceeds `math.MaxInt32`.

A server need not support continuation points. If `MoreElements` is `"true"` or `"1"` while
`ContinuationPoint` is empty, the server left elements out and the result can't be continued:
raise `MaxElementsReturned` (0 sets no limit) or narrow the filters.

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
var opcErr *gopcxmlda.OpcResponseError
if errors.As(err, &opcErr) {
    log.Print(err) // some items failed; the others are in the response
} else if err != nil {
    log.Fatal(err)
}
for _, item := range readResponse.Response.ItemList.Items {
    fmt.Println(item.ClientItemHandle, item.Value.Value)
}
```

Without any items `Read` returns an error and sends nothing, as the specification requires at
least one (section 3.3.1). The same applies to `Write` and `Subscribe`.

An item's `Value.Value` is `nil` if the server returned no value for it or a null value
(`xsi:nil="true"`), e.g. for a write-only item, and in the case of a failed item described
below. Check for `nil` before using a type assertion that panics. The same applies to the
values returned by `Subscribe`, `SubscriptionPolledRefresh`, `Browse` and `GetProperties`.

A server may leave out the quality of a good value: an empty `Quality.QualityField` on an
item with a value and no error code means good. So check for `""` as well as `"good"` and
`"goodLocalOverride"`.

A number or boolean that the server sends empty without `xsi:nil="true"` is not read as 0
or `false`: the call returns an error and nothing of the response. The same holds for an
empty element of a numeric or boolean array, even one marked `xsi:nil`.

The exception is an item, or a property in `Browse` and `GetProperties`, whose own
`ResultID` is an error code (see [Errors](#errors)). The server has then already said that
there may be no useful value, so an empty number, boolean, `dateTime`, `date` or `time` and
an empty `<Value/>` without `xsi:type` give a `nil` value: the response is kept and returned
along with the `*OpcResponseError`. The exception does not extend to empty elements of an
array, or to content that isn't empty but invalid. Without an error code, an empty
`dateTime`, `date` or `time` and a `<Value/>` without `xsi:type` can't be decoded either.

Any other value that can't be decoded, for whatever reason, discards the whole response.
This applies to `Write`, `Subscribe` and `SubscriptionPolledRefresh` as well, where the
server has already acted by then: the values are written, the subscription is created
(its `ServerSubHandle` is lost with the response), or the changes are delivered.

#### Request options
The options map of `Read`, `Write`, `Subscribe` and `SubscriptionPolledRefresh` is sent
verbatim as attributes of the request's `<Options>` element (except `Read`'s `"MaxAge"`, see
below, and `Write`'s `"ReturnValuesOnReply"`, see [Write](#write)). XML whitespace around a
key is trimmed; a key that is empty then is left out, and two keys that are equal then are an
error. A value is sent in its text form. `nil` and a nil pointer, slice, map, channel or
function are errors, even with a `String` method, and so is a slice, map, struct, pointer,
channel or function without a `String` method (or one like it). For `Read`'s `"MaxAge"`, only
`nil` and a nil `*int` mean "not set". A key has to be an XML name without a colon (no space,
quote or `<` within it, for example), and values follow [Text in requests](#text-in-requests);
which attribute a key names is not checked. The attributes the specification defines there are
`ReturnErrorText`, `ReturnDiagnosticInfo`, `ReturnItemTime`, `ReturnItemPath`,
`ReturnItemName`, `RequestDeadline`, `ClientRequestHandle` and `LocaleID`; names are
case-sensitive. Other keys, e.g. `WaitTime`, do not set the request attribute of that name;
`ReturnValuesOnReply` does so for `Write` only. The `ClientRequestHandle` argument replaces a
key of that name.

`Server.LocaleID` is sent with every request that can carry a locale (all but
`SubscriptionCancel`), so that texts come in that language. If it is empty, no `LocaleID`
is sent and the server uses its default locale. A `"LocaleID"` key in the options map
takes precedence; an empty string there is sent as it is and asks for the invariant
(culture-insensitive) locale, which a server may or may not support. Only `Read`, `Write`,
`Subscribe` and `SubscriptionPolledRefresh` take an options map, so `GetStatus`, `Browse`
and `GetProperties` can't ask for the invariant locale.

A `RequestDeadline` may be passed as a `time.Time` or a `*time.Time`; it is sent as an
`xsd:dateTime` in UTC. A year outside 0 to 9999 is an error, and nothing is sent.

With `"ReturnDiagnosticInfo": true` the server is asked for verbose, server-specific
diagnostic information, which each returned item carries in `TItem.DiagnosticInfo`.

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
var opcErr *gopcxmlda.OpcResponseError
if errors.As(err, &opcErr) {
    log.Print(err) // some items failed; the others are in the response
} else if err != nil {
    log.Fatal(err)
}
fmt.Println(readResponse.ItemResults())
```

The option also takes a `time.Duration`, which is cut to whole milliseconds. A negative one is
an error, even one of less than a millisecond, as is every value outside 0 to `math.MaxInt32`
milliseconds.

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
`Quality` and `Timestamp` set in a `TItem` are not sent.

A `ValueTypeQualifier` of `date`, `time` or `duration`, with any prefix or none, is sent too,
with the prefix `xsd`. The specification uses it for a `date` or `time` transmitted as
`dateTime` and a `duration` transmitted as `string` (section 2.7.1), so an item read that way
can be written back with `Value.Type` and `ValueTypeQualifier` kept. Any other qualifier is left
out without an error: a server may set one on a value of another type, where it is to be ignored
(section 3.1.5). The qualifier doesn't change the type the value is sent as and isn't checked
against it. It changes the text of one kind of value only: a `time.Duration` or
`*time.Duration` sent as a `string` with the qualifier `duration` is written as an
`xsd:duration`, e.g. `PT1H30M`, not in Go's form.

By default the server is asked to read the items after the write and to return their values
(`ReturnValuesOnReply` is sent as true). Set the option `"ReturnValuesOnReply": false` to
switch that off; the returned items then have no values. The option takes a `bool` or one of
the strings `"true"`, `"false"`, `"1"` and `"0"`, around which XML whitespace is ignored;
anything else, also `nil`, is an error, and nothing is sent.

With `ReturnValuesOnReply` true the specification says that the server returns `E_WRITEONLY`
and a null value for a write-only item (section 3.4.1), so `Write` returns an
`*OpcResponseError` naming that item although its value may have been written. The code is
about returning the value: don't repeat the write because of it alone. With false no value is
returned, so that this code is not to be expected.

`Value.Value` must not be `nil`, even if `Value.Type` is set: `Write` then returns an
error without contacting the server. Keep this in mind when writing back values from a
`Read`, which are `nil` for null values.

Without a `Value.Type`, `Write` infers the type from the Go type of `Value.Value` (e.g.
`int` for an `int`, `ArrayOfDouble` for a `[]float64`). Set `Value.Type` to force another
one: `TValue{Type: "ArrayOfDecimal", Value: []float64{1.5}}` is sent as an array of
`decimal` elements. A value returned by `Read` is written back in its own type if its `Type`
is kept, except for the elements of an `ArrayOfAnyType`: only their Go values are kept, so a
`byte` element is written as `short`, `unsignedByte` as `unsignedShort`, `unsignedInt` as
`unsignedLong`, `decimal` as `double`, `date` and `time` as `dateTime`, `duration` and
`QName` as `string`, and a nested array as a nested `ArrayOfAnyType`; a null element makes
`Write` return an error. Infinities and NaN can be written as `float` or `double`, but are
an error for `decimal` and the integer types, which have no such values. A `float32` or
`float64` is sent as `decimal` in fixed-point notation; any other value has to come out as a
plain decimal number by itself, so the string `"1e6"`, a `*big.Rat` of 1/4 or a named float
type holding 1e6 is an error too. An integer type is just as strict with a `*big.Rat`, a
`*big.Float` or a named float type: its text has to be an integer literal. That of a
`*big.Rat` never is, not even of a whole one (`4/1`), nor is that of a whole `*big.Float`
with an exponent (`1e+06`). A string may omit the digits before or after the point (`".5"`,
`"5."`) and have surrounding whitespace; it is sent as given.

A `time.Time` is sent as `dateTime`, or with `Type: "date"` or `Type: "time"` as only its date
or time of day, each with its zone. A zone offset in XML has no seconds. A time whose offset
does, such as the historical local mean time +00:53:28, is therefore sent as the same instant
in UTC. A `date` is no instant: it keeps its day, with the offset cut to minutes. `Write`
returns an error without contacting the server for a zone offset beyond 14 hours in either
direction and, except for a `time`, which has no year, for a year outside 0 to 9999.
A `time.Duration` or `*time.Duration` with `Type: "duration"` is sent as an `xsd:duration`, e.g.
`PT1H30M`. So is one with `Type: "string"` in an item whose `ValueTypeQualifier` is `duration`;
with any other `Type`, or as a `string` without that qualifier, it is sent in Go's form, e.g.
`1h30m0s`, which is an error for a `decimal`.

A string value, like every other text, has to be one XML can carry, see
[Text in requests](#text-in-requests).

A number outside the range of its integer type makes `Write` return an error without
contacting the server, be it a single value or an array element and whether the type is
inferred or set: `byte` is -128 to 127, `unsignedByte` 0 to 255, `short`, `int` and `long`
are the signed 16-, 32- and 64-bit integers, `unsignedShort`, `unsignedInt` and
`unsignedLong` the unsigned ones. Go's `int` and `uint` are inferred as `int` and
`unsignedInt`, which are 32-bit; pass larger values as `int64` or `uint64`, which are sent
as `long` and `unsignedLong`. A fraction for an integer type is an error too, as is a finite
`float64` beyond the range of `float` (about ±3.4e38) with `Type: "float"`; within it, the
server gets more digits than a `float` holds and rounds. A negative zero is sent as `0` in
the unsigned types. Strings are sent as given: neither their range nor their form is
checked, except for `decimal`. There is no `ArrayOfUnsignedByte` in OPC XML-DA, which
carries bytes as `base64Binary` (section 2.7.1), so the library doesn't know it as an array
type: a `[]int{300}` with that `Type` is sent under that name with `int` elements, checked
against the range of `int` only.

`Write` does not check that the Go type matches a set `Value.Type`, but it returns an error
without contacting the server if the value can't be sent as that type at all: a pointer,
map, struct, channel or function (unless it is a `time.Time` or has its own text form, like
a `*big.Int`), a slice for a type other than `ArrayOf...` (except a `[]byte` for
`base64Binary`), or a single value for an `ArrayOf...` type. Own text forms count for single
values only: array elements must be of the basic Go types or `time.Time`, not named types (a
`[]*big.Int` as `ArrayOfDecimal` fails with "unknown type"; in an `ArrayOfAnyType` an element
may also be a slice), and a slice type with a `String` method counts as a slice, so it is
rejected for a scalar type. A named type of `[]byte`, such as `json.RawMessage` or `net.IP`,
is treated like a `[]byte`: it is sent as `base64Binary`, not as its text.

To write values of different types as one array, set `Type: "ArrayOfAnyType"` with a
`[]interface{}`. Each element is sent in the type inferred from its Go type; an element
may be a slice itself, a nested `[]interface{}` is sent as a nested `ArrayOfAnyType`, up to
the [limit for nesting](#nesting-of-values).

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
if subscribeResponse.Response.ServerSubHandle == "" {
    log.Fatal("no subscription was created: ", err)
}
if err != nil {
    log.Print(err) // some items were rejected, but the subscription exists
}
```

Client item handles that you supply must be unique: a refresh usually returns only some of
the items, and the handle is what identifies them (section 3.5.1). The library does not check
this; the handles it generates are unique.

Each item's `DeadBand`, `RequestedSamplingRate` and `EnableBuffering` are always sent, so a
`RequestedSamplingRate` left at 0 requests the fastest practical rate, not the server's
default. If the server rejects an item, `err` is an `*OpcResponseError` (see
[Errors](#errors)). `ServerSubHandle` is empty if it rejected all items; otherwise the
subscription exists despite the error and has to be canceled when it isn't used.

`Subscribe` returns an error without contacting the server if there are no items, if the
subscription ping rate or an item's `RequestedSamplingRate` exceeds `math.MaxInt32`, or if
an item's `DeadBand` is not between 0 and 100 (percent).

### SubscriptionPolledRefresh and SubscriptionCancel
```go
// subscribeResponse is the response of Subscribe above.
serverSubHandle := subscribeResponse.Response.ServerSubHandle
serverTime := gopcxmlda.TServerTime{ServerTime: subscribeResponse.Response.Result.ReplyTime}
var pollRequestHandle string
for i := 0; i < 10; i++ {
    // The server holds the request until serverTime + 1000 ms.
    refresh, err := s.SubscriptionPolledRefresh(context.Background(), serverSubHandle, 1000, "ns1", &pollRequestHandle, nil, serverTime)
    var invalid *gopcxmlda.InvalidServerSubHandlesError
    var opcErr *gopcxmlda.OpcResponseError
    if errors.As(err, &invalid) {
        log.Print(err) // the subscription is gone
        break
    } else if errors.As(err, &opcErr) {
        log.Print(refresh.ItemResults()) // some items failed; go on with the others
    } else if err != nil {
        log.Print(err)
        break // cancel the subscription below
    }
    for _, item := range refresh.Response.ItemList.Items {
        fmt.Println(item.ClientItemHandle, item.Value.Value)
    }
    // Keep the previous time if the reply carries none.
    if replyTime := refresh.Response.Result.ReplyTime; !replyTime.IsZero() {
        serverTime.ServerTime = replyTime
    }
}

var cancelRequestHandle string
if _, err := s.SubscriptionCancel(context.Background(), serverSubHandle, "ns1", &cancelRequestHandle); err != nil {
    log.Print(err)
}
```

`SubscriptionPolledRefresh` returns an error without contacting the server if the handle is
empty, e.g. because `Subscribe` created no subscription.

The third argument of `SubscriptionPolledRefresh` is a hold offset in milliseconds, not the
ping rate of `Subscribe`: it is added to `TServerTime.ServerTime` (or, with
`UseClientTime`, to the client's clock) to form the absolute `HoldTime`. Use the
`ReplyTime` of the previous response. A `HoldTime` that a `dateTime` can't express (see
[Write](#write)) is an error, and nothing is sent. `WaitTime` is always 500 ms and `ReturnAllItems`
false. The HTTP timeout (`Server.Timeout`, default 10 s, applied when the client is first
created) must be longer than the hold offset plus 500 ms plus the network round trip.

With a zero `TServerTime{}` no `HoldTime` is sent. The specification says for that case
"If HoldTime is missing, then WaitTime is ignored": the server is not asked to hold the
request back or to wait for changes, so pace a polling loop yourself or pass a time.

So keep the previous `ReplyTime` when a call failed or the reply carried none. Passing the
zero time on instead sends no `HoldTime`: by the specification the server then ignores
`WaitTime` and answers at once, and the loop is no longer throttled. Servers have been seen
that wait the 500 ms all the same when nothing has changed, so rely on neither.

`ReplyTime` and `ReceiveTime` are returned as the server sent them, with the zone it named.
Don't take them for the current time: servers have been seen that send them one or two
hours off, apparently a local time marked as UTC, while the `Timestamp` of their items is
right. As `TServerTime.ServerTime` the `ReplyTime` is still the right choice, since the
server compares the `HoldTime` with the same clock. `UseClientTime` needs the two clocks to
agree, so it can't be relied on with such a server.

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
var opcErr *gopcxmlda.OpcResponseError
if errors.As(err, &opcErr) {
    log.Print(err) // e.g. a property an item lacks; the others are in the response
} else if err != nil {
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
Every method returns an error, and doesn't panic, when it is called on a nil `*Server`.

A SOAP fault is returned as `*SoapFaultError`, even if it has no faultcode. A response with
neither a SOAP fault nor the response element of the called operation, such as the login
page of a proxy, is an error too, and nothing of it is returned.

`*OpcResponseError` is returned if and only if the response has at least one error code,
as the `ResultID` of an item or property or in an `<Errors>` element; the response is
returned as well, with the values of the items that did not fail. An error code is every
`ResultID` whose local name (the part after a prefix) does not start with `S_`;
the comparison is case-sensitive and ignores surrounding whitespace.

`<Errors>` only adds texts: with `ReturnErrorText` false the error has no `Text`, but its
`Items` still name what failed. It is false by default in `Browse` and `GetProperties`, and
true in `Read`, `Write`, `Subscribe` and `SubscriptionPolledRefresh`.

`Browse`, `GetProperties`, `Read` and `SubscriptionPolledRefresh` routinely return this
error next to a usable response, e.g. for an item that lacks an optional property
(`E_INVALIDPID`) or for a write-only item (`E_WRITEONLY`). `Write` does so for a write-only
item too, unless `ReturnValuesOnReply` is false, see [Write](#write). Use `errors.As` to tell
it from a failed call.

An item gets the text of the first `<Errors>` element whose `ID` is the same as its `ResultID`,
prefix included and surrounding whitespace ignored. Only if there is none, it gets that of the
first one with the same local name, because some servers use another prefix on every element.
`OpcErrors.TextFor` follows the same rule. So a vendor's `v:E_RANGE` is not given the text of a
`da:E_RANGE` as long as the server sent one for it.

Success codes such as `S_CLAMP`, `S_UNSUPPORTEDRATE` or `S_DATAQUEUEOVERFLOW`, with which
the response is usable, produce no error: look for them in `ItemResults()`. If the response
has both, the error lists both, and `ItemResult.Failed()` tells them apart.

A lost subscription shows up as `*InvalidServerSubHandlesError` or as a SOAP fault with
`E_NOSUBSCRIPTION`, depending on the server. To detect both, check for the first with
`errors.As`, and for the second with `errors.As` for a `*SoapFaultError` whose `FaultCode`
matches: `gopcxmlda.SameResultID(fault.FaultCode, "E_NOSUBSCRIPTION")`. An empty
`<InvalidServerSubHandles/>` in a response names no handle and is ignored.

## Limits and deliberate choices

### Encoding of responses
- A response has to be UTF-8, with or without a byte order mark, and its XML declaration,
  if it has one, may name no other encoding than `UTF-8` (in any letter case). UTF-16,
  ISO-8859-1, ISO-8859-15, Windows-1252, a declared `US-ASCII` or the spelling `UTF8` are
  errors, as are Latin-1 bytes without a declaration: nothing is converted. The `charset`
  of the HTTP `Content-Type` header is not evaluated.
- For a server that answers in another encoding, set `Server.Client` to an `http.Client`
  (with a `Timeout`, which then replaces `Server.Timeout`, and a `CheckRedirect`, see
  [Redirects](#redirects)) whose `Transport` is a
  `http.RoundTripper` that converts the response body to UTF-8 and changes the encoding
  named in its XML declaration. Requests are always sent as UTF-8.

### Values read
- `decimal` is decoded into a `float64`, which keeps about 15 to 17 significant digits:
  `922337203685477.5807` is read as `922337203685477.6`.
- A `dateTime`, `date` or `time` without a zone is taken as UTC. A `date` is its midnight,
  a `time` is on January 1st of year 0. A zone other than `Z` or an offset from `-14:00`
  to `+14:00`, the range of XML Schema, is an error.
- A `dateTime` or `date` with a year above 9999 or a negative year can't be read, because
  Go's time parsing does not take it, and discards the whole response.
- Some forms XML Schema does not allow are accepted. `float`, `double` and `decimal` take
  digit separators (`1_000`), hexadecimal floats (`0x1p4`) and `Infinity`, `inf` and `nan`
  in any letter case; `decimal` also takes exponents, `INF` and `NaN`, so it can be an
  infinity or NaN. Booleans may also be `True`, `TRUE`, `T`, `t`, `False`, `FALSE`, `F` or
  `f`. A `dateTime` or `time` may have a comma before the fraction of a second (`05:00:00,5`)
  and an hour of one digit (`5:00:00`), because Go's `time.Parse` accepts both. This is not
  made stricter on purpose: that could discard the responses of real servers.
- A single value is not checked against the range of its declared type, only against that
  of the Go type: `byte` 128 is read as `int16(128)`, `unsignedByte` 256 as `uint16(256)`,
  `unsignedInt` 4294967296 as a `uint64` and, on 64-bit platforms, `int` 2147483648 as an
  `int`. Such a value can't be written back in its type. Elements of `ArrayOfByte` and
  `ArrayOfUnsignedByte` are checked. Those of `ArrayOfInt` and `ArrayOfUnsignedInt` are
  `int` and `uint`, so they are only limited to 32 bits on 32-bit platforms.
- `duration` and `QName` values are the text sent (a `duration` without surrounding
  whitespace) and are not validated. No namespace prefix is resolved, neither in a `QName`
  value nor in `xsi:type`: the latter's prefix is kept in `TValue.Namespace`, declared or
  not, and the type is chosen by the local name alone. `SameResultID` and
  `ItemResult.Failed` look at local names only, too. The text of a `ResultID` is chosen by the
  prefix as sent and then by the local name (see [Errors](#errors)), not by the namespace: two
  prefixes for one namespace match by the local name, and one prefix bound to two namespaces in
  different elements can't be told apart.
- A null element (`xsi:nil="true"`) is `""` in an `ArrayOfString` and `nil` in an
  `ArrayOfAnyType`; in numeric, boolean and `dateTime` arrays it is an error.
- The known types are those listed in the documentation of `TValue`. Any other one, e.g.
  `integer`, `anyURI` or `ArrayOfQName`, discards the whole response, as does a `<Value>`
  with neither `xsi:type` nor `xsi:nil="true"`, even an empty one.
- Child elements inside a single value or an array element of a simple type are skipped
  together with their text: the string `a<x>5</x>b` is read as `ab`.

### Nesting of values
- A value may nest at most 64 levels deep, in both directions: the value itself is the first
  level, and the elements of an `ArrayOfAnyType`, single values as well as arrays, are one
  level below it. The elements of a typed array such as `ArrayOfInt` don't count.
- A response with a value that nests deeper is discarded with an error. For such a value,
  `Write` returns an error without contacting the server; a slice that contains itself is one,
  too.
- The limit is one of depth, not of size, when writing. A value whose slices share their
  children, e.g. `n = []interface{}{n, n}` repeated level by level, doubles with each level and
  can take arbitrarily long and much memory well below the limit. The library doesn't detect
  that.
- An array within an `ArrayOfAnyType` is read as a `[]interface{}` and written back as an
  `ArrayOfAnyType` itself, whose elements then do count. A typed array read on the last level
  can therefore not be written back, unless it is empty.

### What requests can't express
- `Write` sends a `time.Time` with `Type: "date"` or `"time"`, and a `duration`, with that
  `xsi:type`, not as the `dateTime` or `string` with a `ValueTypeQualifier` that the
  specification describes (section 2.7.1). The type is not changed and no qualifier is added:
  for that form, set `Type` to `"dateTime"` or `"string"` and `TItem.ValueTypeQualifier` to the
  intended type yourself, see [Write](#write).
- `Read` can set `MaxAge` for the list and per item, but no `ReqType` and no list-level
  `ItemPath`. `Subscribe` sets `DeadBand`, `RequestedSamplingRate` and `EnableBuffering`
  per item only, not for the list, and has no `ReqType` or list-level `ItemPath`.
- `SubscriptionPolledRefresh` polls one `ServerSubHandle` per call, and its response is read
  as a single `ItemList`.
- `Browse` can't ask for single properties by name, only for all of them
  (`ReturnAllProperties`); use `GetProperties` for that. `MoreElements` of its response is
  the string as sent, e.g. `"true"` or `"1"`; it may be set without a `ContinuationPoint`, see
  [Browse](#browse).
- `GetProperties` sends each of its `PropertyNames` as a `QName` whose default namespace is
  that of OPC XML-DA, so an unprefixed name is a standard property. A prefix only resolves if
  the request declares it (the `namespace` argument, `xsd`, `xsi`). A vendor property, which
  "must be qualified with a vendor-specific namespace" (section 3.1.10), can therefore not be
  asked for by name, only with `ReturnAllProperties`, and a `Name` returned with a prefix of
  the server's own can't be passed back as it is.
- `Write` sends the text of a `QName` value as given, so its prefix has to be one the request
  declares (`xsd`, `xsi` or the `namespace` argument). A `QName` read with a prefix that the
  server chose can't be written back unchanged, as "QNames are equal only if the name and the
  namespace are equal" (section 2.7.1).

### Responses, HTTP and logging
- A `RevisedSamplingRate` of 0 in a `Subscribe` response can also mean that the server sent
  none.
- `SoapFaultError.Detail` is only the text directly inside `<detail>`. Child elements are
  dropped with their text, so a detail made of elements alone leaves it empty or blank.
  The `<faultactor>` of a fault is not returned.
- The errors the methods return are also written to the standard `log` package, including
  item names and server texts, with control characters masked and up to a limited length
  (see [Security](#security)). There is no switch for this library alone.
- The text of an `*OpcResponseError` is shortened if its texts or lists are long. Its fields
  hold everything.

## Security
- **Transport:** requests are sent to `Server.Url` as it is. Over plain `http`, anyone on
  the network path can read and alter requests and responses, including written values.
  Use `https` where the server offers it.
- **Redirects:** the HTTP client that the library creates doesn't follow them, see
  [Redirects](#redirects).
- **Responses:** limited in size (`Server.MaxResponseBytes`, see
  [Response size](#response-size)), and a value may nest at most 64 levels deep (see
  [Nesting of values](#nesting-of-values)). A
  response beyond either limit is discarded with an error. The size limit doesn't bound the
  memory used: at the default, a hostile response can still demand close to 1 GB. Set a
  lower limit if the process has a memory budget.
- **Returned items:** a response can't set the fields of a `TItem` that only requests use
  (`MaxAge`, `RequestedSamplingRate`, `EnableBuffering`, `DeadBand`), so a returned item
  that you send again carries none that the server chose.
- **Log entries:** errors are also written to the standard `log`. Each is a single line of
  limited length, in which control characters are shown as escapes such as `\n`. The text
  of the returned error can contain them unescaped.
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
#    Checked for pull requests as well: format (gofmt must print nothing), vet, also of
#    the live tests, and 32-bit.
gofmt -l . && go vet ./... && go vet -tags live ./... && GOARCH=386 go test ./...

# 2. Live, read-only: needs a reachable server in OPC_URL (environment or .env).
go test ./... && go test -tags live -run '^TestLive' -v .
```

The items the live tests use differ per server and can be set in the environment or
`.env` (comma-separated; unset variables fall back to built-in defaults):

| Variable | Used by |
|---|---|
| `OPC_URL` | all live tests (required; the tests are skipped without it) |
| `OPC_READ_ITEMS` | `TestLiveRead`, `TestLiveWithoutLocaleID` |
| `OPC_BROWSE_ITEM` | `TestLiveBrowse` (ItemName of the starting element) |
| `OPC_PROPERTY_ITEMS` | `TestLiveGetProperties` |
| `OPC_SUBSCRIBE_ITEMS` | `TestLiveSubscribe`, `TestLivePolledRefreshWithoutHoldTime` |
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

Beyond the seed corpus that runs with every `go test`, `go test -fuzz='^FuzzValueUnmarshalXML$'`
searches for inputs that make value decoding panic, `-fuzz='^FuzzWriteRoundTrip$'` for written
values that aren't read back as documented, and `-fuzz='^FuzzResponse$'` for responses that
make a method panic, hang or return a contradictory result.
