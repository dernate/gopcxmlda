package gopcxmlda

import (
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Server represents a server connection with address, port, locale ID, and timeout.
//
// A *Server is safe for concurrent use by multiple goroutines once constructed: the
// lazy initialization of Client/Timeout on first request is guarded by mu. Do not
// copy a Server after it has been used (the same rule that applies to sync.Mutex and
// http.Client).
//
// All text a method sends - names, paths, handles, locale, options, filters, property names,
// namespace and written values - has to be valid UTF-8 and may only contain characters XML
// 1.0 can carry: tab, LF, CR and everything from U+0020 on except surrogates, U+FFFE and
// U+FFFF. Otherwise the method returns an error and sends nothing. The keys of an options
// map also have to be XML names without a colon, as they become attribute names; XML
// whitespace around them is trimmed, see Read. A namespace argument is the prefix the request gives the OPC XML-DA
// namespace: it has to be an XML name without a colon, and none of SOAP-ENV, SOAP-ENC, xsi,
// xsd, xml and xmlns, which are bound to other namespaces.
//
// Responses have to be UTF-8; another encoding is an error. The README says how a custom
// Client can convert it.
type Server struct {
	Url *url.URL // URL of the server
	// LocaleID is the locale asked for in every request that can carry one (all but
	// SubscriptionCancel), e.g. "de-DE". If empty, none is sent and the server uses its
	// default locale. A "LocaleID" key in the options of Read, Write, Subscribe or
	// SubscriptionPolledRefresh takes precedence.
	LocaleID string
	Timeout  time.Duration // Timeout duration for the connection
	Client   *http.Client  // HTTP client used for requests. Created lazily (using Timeout) if nil, and then reused.

	// The Client created if Client is nil follows no redirect: a redirect response is
	// returned as an error naming its target. A Client set by the caller is used as it
	// is, so the caller is then responsible for its redirect policy (CheckRedirect).
	// net/http's default follows redirects: on 307 and 308 it sends the whole request -
	// including the values of a Write - to the address the response names. On 301, 302 and
	// 303 it repeats the request there as a GET without a body, so a Write is not executed
	// but can still look answered.

	// ContentType overrides the HTTP Content-Type header of every request. Leave it
	// empty to send DefaultContentType (text/xml; charset=utf-8), which is what OPC
	// XML-DA's SOAP 1.1 binding requires and what virtually every server accepts. Set
	// it only for a server that insists on something else, e.g.
	// "application/soap+xml" - the value sent by earlier versions of this package.
	ContentType string

	// MaxResponseBytes limits the size of a response body, counted after decompression.
	// A longer response is an error and nothing of it is decoded; use errors.As with an
	// *http.MaxBytesError to detect it. Zero or negative means DefaultMaxResponseBytes,
	// 8 MiB.
	//
	// The limit bounds the bytes read, not the memory used: decoding needs roughly 5 times
	// the size of an ordinary Read response at its peak, but up to about 100 times that of
	// one built for the purpose, which is close to 1 GB at the default. If the process has
	// to stay within a memory budget, set the limit to about a hundredth of it.
	MaxResponseBytes int64

	mu sync.Mutex // guards lazy initialization of Client/Timeout in send()
}

type TBaseResult struct {
	ServerState         string    `xml:"ServerState,attr"`
	RevisedLocaleID     string    `xml:"RevisedLocaleID,attr"`
	ReplyTime           time.Time `xml:"ReplyTime,attr"`
	ReceiveTime         time.Time `xml:"RcvTime,attr"`
	ClientRequestHandle string    `xml:"ClientRequestHandle,attr"`
}

type TBodyBase struct {
	Fault TSoapError `xml:"Body>Fault"`
	//Id    string     `xml:"Body>id,attr"`
}

// TGetStatus represents the structure for getting the status of the server.
type TGetStatus struct {
	TBodyBase
	Response TGetStatusResponse `xml:"Body>GetStatusResponse"`
}

type TGetStatusResponse struct {
	Result TBaseResult `xml:"GetStatusResult"`
	Status TStatus     `xml:"Status"`
	Errors OpcErrors   `xml:"Errors"`
}

type TStatus struct {
	ProductVersion string `xml:"ProductVersion,attr"`
	// StartTime is deliberately a string, as sent: its exact dateTime format is up to
	// the server and is not guaranteed to be strict RFC 3339. Parse it yourself if you
	// need a time.Time.
	StartTime  string `xml:"StartTime,attr"`
	StatusInfo string `xml:"StatusInfo"`
	VendorInfo string `xml:"VendorInfo"`
	// SupportedLocaleIDs and SupportedInterfaceVersions may occur several times in a
	// response; each field holds only the last one. Use SupportedLocaleIDList and
	// SupportedInterfaceVersionList to get all of them.
	SupportedLocaleIDs         string `xml:"SupportedLocaleIDs"`
	SupportedInterfaceVersions string `xml:"SupportedInterfaceVersions"`
	// SupportedLocaleIDList and SupportedInterfaceVersionList hold all entries in the
	// order of the response; nil if there is none.
	SupportedLocaleIDList         []string `xml:"-"`
	SupportedInterfaceVersionList []string `xml:"-"`
}

// TRead represents the structure for reading values from the server.
type TRead struct {
	TBodyBase
	Response TReadResponseR `xml:"Body>ReadResponse"`
}

type TReadResponseR struct {
	Result   TBaseResult `xml:"ReadResult"`
	ItemList TItemList   `xml:"RItemList"`
	Errors   OpcErrors   `xml:"Errors"`
}

type TItemList struct {
	Items []TItem `xml:"Items"`
}

// TItem represents both a request-side item (Read/Write/Subscribe input) and a
// response-side item (populated by the server). Which fields are meaningful depends
// on which direction the TItem travels:
//
//   - Read/Write requests use ItemName, ItemPath and Value (Value.Value/Value.Type on
//     Write; on Read only ItemName/ItemPath need to be set).
//   - Write requests additionally use ValueTypeQualifier, but nothing else of a TItem:
//     Quality and Timestamp are not sent, and the ClientItemHandle comes from Write's
//     ClientItemHandles.
//   - Read requests additionally use MaxAge, which has no effect outside of Read.
//   - Subscribe requests additionally use RequestedSamplingRate, EnableBuffering and
//     DeadBand, which have no effect outside of Subscribe.
//   - Responses (Read/Write/Subscribe/SubscriptionPolledRefresh results) populate
//     Timestamp, ClientItemHandle, Value, Quality, ValueTypeQualifier, DiagnosticInfo and
//     Error; MaxAge, RequestedSamplingRate, EnableBuffering and DeadBand are never set by
//     the server and stay zero-valued.
type TItem struct {
	Timestamp        time.Time `xml:"Timestamp,attr"`
	ClientItemHandle string    `xml:"ClientItemHandle,attr"`
	ItemName         string    `xml:"ItemName,attr"`
	Value            TValue    `xml:"Value"`
	Quality          TQuality  `xml:"Quality"` // zero if none was sent; with a value and no error that means good, see TQuality
	ItemPath         string    `xml:"ItemPath,attr"`
	Error            string    `xml:"ResultID,attr"`
	// ValueTypeQualifier is set by the server when the value's intended type differs from
	// the type it is transmitted as. The specification transmits xsd:date and xsd:time as
	// dateTime and xsd:duration as string, and names the intended type here, e.g.
	// "xsd:duration" on a Value of type string.
	//
	// Write sends it if it is "date", "time" or "duration", with any prefix or none and
	// optionally surrounded by XML whitespace, and always with the prefix xsd. Anything else
	// is left out: on values of all other types the qualifier is to be ignored. It does not
	// change the type that Value is sent as, nor is it checked against Value. It changes the
	// text of one kind of value only: a time.Duration or *time.Duration sent as a string with
	// the qualifier duration is written as an xsd:duration, e.g. "PT1H30M". The other requests
	// ignore it.
	ValueTypeQualifier string `xml:"ValueTypeQualifier,attr"`
	// DiagnosticInfo is the server's verbose, server-specific diagnostic information
	// about the item, requested with the option "ReturnDiagnosticInfo" (on responses
	// only). It is empty if the server sent none.
	DiagnosticInfo string `xml:"DiagnosticInfo"`

	// Request-only fields, used solely by Subscribe(); ignored by Read()/Write() and
	// never populated on a response: xml:"-" keeps encoding/xml from filling them from
	// elements of the same name.
	RequestedSamplingRate uint    `xml:"-"` // in milliseconds; 0 is the fastest practical rate, see Subscribe
	EnableBuffering       bool    `xml:"-"`
	DeadBand              float64 `xml:"-"`

	// MaxAge is a request-only field, used solely by Read(); it is ignored by
	// Write()/Subscribe()/GetProperties() and never populated on a response. It maps to
	// the MaxAge attribute of the OPC-XML-DA ReadRequestItem: the maximum age, in
	// milliseconds, that a value from the server's cache may have before the server has
	// to obtain a fresh value from the underlying device.
	//
	// A nil MaxAge omits the attribute for this item, which lets the list-level MaxAge
	// (the "MaxAge" key of Read's options map) apply. A non-nil MaxAge overrides the
	// list level for this item. Per the specification a MaxAge of 0 - and, when omitted
	// at every level of the hierarchy, no MaxAge at all - requests the most accurate
	// data available, i.e. a device read; sending 0 explicitly states that intent
	// instead of relying on the server to implement the default that way. Valid values
	// are 0 to math.MaxInt32 (the attribute is an xs:int); Read rejects anything else.
	//
	// Use MaxAgeMillis or MaxAgeDevice to construct the pointer.
	MaxAge *int `xml:"-"`
}

// TValue represents the structure for the value of an item.
//
// On responses, Type and Namespace hold the local name and prefix of the value's
// xsi:type, without surrounding whitespace, and Value holds the decoded value:
//
//	string, QName, duration                    string (duration in its lexical form, "P1DT2H")
//	boolean                                    bool
//	int                                        int
//	long                                       int64
//	unsignedLong, unsignedInt                  uint64
//	short, byte                                int16
//	unsignedShort, unsignedByte                uint16
//	float                                      float32
//	double, decimal                            float64
//	dateTime, date, time                       time.Time (UTC if the value has no zone)
//	base64Binary                               []byte
//	OPCQuality                                 TQuality
//	ArrayOf...                                 []interface{}
//
// The elements of an array don't all have the Go type listed above for their scalar type,
// so assert these:
//
//	ArrayOfString                              string
//	ArrayOfBoolean                             bool
//	ArrayOfByte                                int8
//	ArrayOfUnsignedByte                        uint8
//	ArrayOfShort                               int16
//	ArrayOfUnsignedShort                       uint16
//	ArrayOfInt                                 int
//	ArrayOfUnsignedInt                         uint
//	ArrayOfLong                                int64
//	ArrayOfUnsignedLong                        uint64
//	ArrayOfFloat                               float32
//	ArrayOfDouble, ArrayOfDecimal              float64
//	ArrayOfDateTime                            time.Time
//
// A dateTime may end a day with 24:00:00, which is the first instant of the following day; as
// a time, 24:00:00 is the same as 00:00:00.
//
// A decimal is held as a float64, which keeps only about 15 to 17 significant digits. A
// single value is not checked against the range of its declared type, only against that of
// the Go type: a byte of 128 is read as int16(128).
//
// Each element of an ArrayOfAnyType has a type of its own and decodes as in the first
// table; a nested array is a []interface{} again.
//
// Value is nil if the response has no <Value> element for the item, if the server sent a
// null value (xsi:nil="true"), e.g. for a write-only item (E_WRITEONLY) or for a
// subscribed item that has no value yet, or if it sent an empty value for an item or
// property that failed (see below). Type and Namespace are then only set if the
// server named a type. Null elements of an ArrayOfAnyType are nil too.
//
// An empty number or boolean, without xsi:nil, is a decoding error, also as an element of
// an array: it is not read as 0 or false. The elements of a typed array can't be null, so
// this includes an empty one marked xsi:nil, except in ArrayOfString, where it is "".
//
// The exception is an item or property whose own ResultID is an error code (see
// ItemResult.Failed): there an empty number, boolean, dateTime, date or time and an empty
// <Value> without a type are no value, i.e. nil, and the response is returned along with
// the *OpcResponseError for that code. This only applies to a single value, not to the
// elements of an array, and only to empty content (at most whitespace), not to invalid
// content. Without such a ResultID all of these are decoding errors.
//
// Any other value that can't be decoded discards the whole response, also that of Write,
// Subscribe and SubscriptionPolledRefresh, where the server has already acted by then: the
// values are written, the subscription is created, or the changes are delivered.
//
// A QName value is kept as sent, including its prefix, which the server chooses.
//
// A response whose values nest more than 64 levels deep is discarded with an error, and Write
// returns an error for such a value. The value is the first level, the elements of an
// ArrayOfAnyType are one level below it.
//
// For values the server transmits in a substitute type (date/time as dateTime,
// duration as string), TItem.ValueTypeQualifier names the intended type.
type TValue struct {
	Type      string `xml:"type,attr"` // Can be set manually to force a specific type; if empty, Write infers it from Value
	Value     interface{}
	Namespace string
}

// TQuality represents the structure for the quality of an item. Attributes that a
// <Quality> element (or a value of type OPCQuality) leaves out get their schema default:
// QualityField "good", LimitField "none" and VendorField "0". Attributes that are sent
// are kept as sent.
//
// Without a <Quality> element the TItem's Quality is the zero value, all fields empty, so
// that "not sent" can be told from "sent". The specification makes the element optional and
// says that a "Good" quality may result in no QualityField, while for "Bad" or "Uncertain"
// one "will be returned" (section 3.1.5). An item with a value and no error ResultID but an
// empty QualityField is therefore good.
type TQuality struct {
	VendorField  string `xml:"VendorField,attr"`
	LimitField   string `xml:"LimitField,attr"`
	QualityField string `xml:"QualityField,attr"`
}

// TBrowseOptions represents the structure for the browse options.
type TBrowseOptions struct {
	// ItemName of the element to start at; see Browse. Empty, together with an empty
	// itemPath, for the top level.
	ItemName string
	// ClientRequestHandle is ignored: Browse sends its ClientRequestHandle parameter.
	ClientRequestHandle string
	// ContinuationPoint of the previous response, to continue a truncated browse.
	ContinuationPoint string
	// MaxElementsReturned is the most elements the server may return, 0 for no limit. A
	// negative value or one over math.MaxInt32 is an error, and nothing is sent.
	MaxElementsReturned int
	// BrowseFilter is "all", "branch" or "item", case-sensitive, or empty for the server's
	// default, "all". Any other value is an error, and nothing is sent.
	BrowseFilter         string
	ElementNameFilter    string
	VendorFilter         string
	ReturnAllProperties  bool
	ReturnPropertyValues bool
	ReturnErrorText      bool
}

// TBrowse represents the structure for browsing items on the server.
type TBrowse struct {
	TBodyBase
	Response TBrowseResponse `xml:"Body>BrowseResponse"`
}

type TBrowseResponse struct {
	// MoreElements is the attribute text as sent, e.g. "true". It is empty if the server
	// omits the attribute, which by the schema's default means false. If it is "true" or "1"
	// while ContinuationPoint is empty, the server left elements out and the result can't be
	// continued: raise MaxElementsReturned (0 sets no limit) or narrow the filters.
	MoreElements      string           `xml:"MoreElements,attr"`
	ContinuationPoint string           `xml:"ContinuationPoint,attr"`
	Result            TBaseResult      `xml:"BrowseResult"`
	Elements          []TBrowseElement `xml:"Elements"`
	Errors            OpcErrors        `xml:"Errors"`
}

type TBrowseElement struct {
	HasChildren bool   `xml:"HasChildren,attr"`
	IsItem      bool   `xml:"IsItem,attr"`
	Name        string `xml:"Name,attr"`
	ItemName    string `xml:"ItemName,attr"`
	ItemPath    string `xml:"ItemPath,attr"`
	// Properties holds the element's item properties when the Browse request asked for
	// them (TBrowseOptions.ReturnAllProperties, with values if ReturnPropertyValues is
	// set); it is empty otherwise.
	Properties []TProperties `xml:"Properties"`
}

type TWrite struct {
	TBodyBase
	Response TWriteResponse `xml:"Body>WriteResponse"`
}

type TWriteResponse struct {
	Result   TBaseResult `xml:"WriteResult"`
	ItemList TItemList   `xml:"RItemList"`
	Errors   OpcErrors   `xml:"Errors"`
}

type TSubscribe struct {
	TBodyBase
	Response TSubscribeResponse `xml:"Body>SubscribeResponse"`
}

type TSubscribeResponse struct {
	ServerSubHandle string      `xml:"ServerSubHandle,attr"`
	Result          TBaseResult `xml:"SubscribeResult"`
	ItemList        TItemListS  `xml:"RItemList"`
	Errors          OpcErrors   `xml:"Errors"`
}

// TItemListS is the item list of a Subscribe response. A RevisedSamplingRate of 0, here
// or on a TSubscribeItemValue, can also mean that the server did not send the attribute.
// Rates are in milliseconds.
type TItemListS struct {
	RevisedSamplingRate int                   `xml:"RevisedSamplingRate,attr"`
	Items               []TSubscribeItemValue `xml:"Items"`
}

type TSubscribeItemValue struct {
	RevisedSamplingRate int   `xml:"RevisedSamplingRate,attr"`
	ItemValue           TItem `xml:"ItemValue"`
}

type TSubscriptionCancel struct {
	TBodyBase
	Response TResponseSC `xml:"Body>SubscriptionCancelResponse"`
}

type TResponseSC struct {
	ClientRequestHandle string    `xml:"ClientRequestHandle,attr"`
	Errors              OpcErrors `xml:"Errors"`
}

type TSoapError struct {
	FaultCode   string `xml:"faultcode"`
	FaultString string `xml:"faultstring"`
	Detail      string `xml:"detail"`
}

type TSubscriptionPolledRefresh struct {
	TBodyBase
	Response TResponseSPR `xml:"Body>SubscriptionPolledRefreshResponse"`
}

type TResponseSPR struct {
	DataBufferOverflow      bool         `xml:"DataBufferOverflow,attr"`
	Result                  TBaseResult  `xml:"SubscriptionPolledRefreshResult"`
	ItemList                TItemListSPR `xml:"RItemList"`
	Errors                  OpcErrors    `xml:"Errors"`
	InvalidServerSubHandles []string     `xml:"InvalidServerSubHandles"`
}

type TItemListSPR struct {
	SubscriptionHandle string  `xml:"SubscriptionHandle,attr"`
	Items              []TItem `xml:"Items"`
}

type TGetProperties struct {
	TBodyBase
	Response TGetPropertiesResponse `xml:"Body>GetPropertiesResponse"`
}

type TGetPropertiesResponse struct {
	Result       TBaseResult     `xml:"GetPropertiesResult"`
	PropertyList []TPropertyList `xml:"PropertyLists"`
	Errors       OpcErrors       `xml:"Errors"`
}

type TPropertyList struct {
	ItemName   string        `xml:"ItemName,attr"`
	ItemPath   string        `xml:"ItemPath,attr"`
	Type       string        `xml:"type,attr"`
	ResultId   string        `xml:"ResultID,attr"`
	Properties []TProperties `xml:"Properties"`
}

type TProperties struct {
	Description string `xml:"Description,attr"`
	ItemName    string `xml:"ItemName,attr"`
	ItemPath    string `xml:"ItemPath,attr"`
	// Name is a QName as sent. The server chooses the prefix, and servers differ
	// ("ns1:accessRights" or "accessRights"), so compare the local name, e.g. with
	// SameResultID, which compares the local names of any two QNames.
	Name  string `xml:"Name,attr"`
	Type  string `xml:"type,attr"`
	Value TValue `xml:"Value"`
	// ResultId is set when the server couldn't return this particular property, e.g.
	// E_INVALIDPID for an optional property the item doesn't have. See ItemResults on
	// TGetProperties and TBrowse.
	ResultId string `xml:"ResultID,attr"`
}

// OpcErrors holds the <Errors> elements of a response. Per the specification these
// are the verbose texts for the unique ResultIDs that occur in the response's items -
// one element per ResultID, each with its own ID and text. See also ItemResults on the
// response types, which pairs each item with its text.
type OpcErrors struct {
	Id   string   `xml:"ID,attr"`   // ID of the first <Errors> element
	Type string   `xml:"type,attr"` // xsi:type of the first <Errors> element
	Text []string `xml:"Text"`      // texts of all <Errors> elements, in order
	// Entries holds every <Errors> element separately, keeping each ID with its own
	// text - which Id/Text alone can't do once there is more than one.
	Entries []OpcError `xml:"-"`
}

// TServerTime is the time SubscriptionPolledRefresh adds its hold offset to, in order to
// form the absolute HoldTime the server compares with its own clock.
//
// Set ServerTime to the server's time, normally Result.ReplyTime of the previous
// Subscribe or SubscriptionPolledRefresh response. With UseClientTime the client's clock
// is used instead and ServerTime is ignored, which needs the two clocks to agree. With
// the zero TServerTime{} no HoldTime is sent. The specification says for that case: "If
// HoldTime is missing, then WaitTime is ignored", so the server is not asked to hold the
// request back or to wait for changes.
type TServerTime struct {
	ServerTime    time.Time
	UseClientTime bool
}

type TPropertyOptions struct {
	ReturnAllProperties bool
	// PropertyNames are the names of the properties to return, ignored if
	// ReturnAllProperties is set. Give standard property names unprefixed, e.g.
	// "accessRights" or "euType". A prefix only resolves if the request declares it (the
	// namespace argument, xsd, xsi), so a vendor property can't be asked for by name, only
	// with ReturnAllProperties, and a Name that the server returned with a prefix of its own
	// can't be passed back as it is.
	PropertyNames        []string
	ReturnPropertyValues bool
	ReturnErrorText      bool
}

// soapResponse is implemented by every SOAP response wrapper and lets doRequest
// extract the fault/error information common to all of them, regardless of the
// concrete response type.
type soapResponse interface {
	fault() TSoapError
	responseErrors() OpcErrors
	itemResults() []ItemResult
}

func (b TBodyBase) fault() TSoapError { return b.Fault }

func (t TGetStatus) responseErrors() OpcErrors                 { return t.Response.Errors }
func (t TRead) responseErrors() OpcErrors                      { return t.Response.Errors }
func (t TBrowse) responseErrors() OpcErrors                    { return t.Response.Errors }
func (t TWrite) responseErrors() OpcErrors                     { return t.Response.Errors }
func (t TSubscribe) responseErrors() OpcErrors                 { return t.Response.Errors }
func (t TSubscriptionCancel) responseErrors() OpcErrors        { return t.Response.Errors }
func (t TSubscriptionPolledRefresh) responseErrors() OpcErrors { return t.Response.Errors }
func (t TGetProperties) responseErrors() OpcErrors             { return t.Response.Errors }
