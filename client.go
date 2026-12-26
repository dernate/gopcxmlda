package gopcxmlda

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
)

// resolveRequestHandle defaults namespace to "ns0" and, if ClientRequestHandle points
// to an empty string, fills it in with a freshly generated one. It returns an error -
// instead of the caller panicking on a nil dereference - if ClientRequestHandle is
// nil, which every exported method used to dereference unconditionally.
func resolveRequestHandle(namespace string, ClientRequestHandle *string) (string, error) {
	if ClientRequestHandle == nil {
		return namespace, errors.New("gopcxmlda: ClientRequestHandle must not be nil")
	}
	if namespace == "" {
		namespace = "ns0"
	}
	if *ClientRequestHandle == "" {
		clientRequestHandle, _, err := GenerateClientHandles(0)
		if err != nil {
			return namespace, err
		}
		*ClientRequestHandle = clientRequestHandle
	}
	return namespace, nil
}

// resolveRequestAndItemHandles is resolveRequestHandle plus generation of
// ClientItemHandles (one per item) when the caller didn't supply any. It also
// validates that a caller-supplied ClientItemHandles has exactly one handle per item;
// a mismatched length would otherwise cause an index-out-of-range panic deep inside
// payload construction.
func resolveRequestAndItemHandles(namespace string, ClientRequestHandle *string, ClientItemHandles *[]string,
	itemCount int) (string, error) {
	if ClientRequestHandle == nil {
		return namespace, errors.New("gopcxmlda: ClientRequestHandle must not be nil")
	}
	if ClientItemHandles == nil {
		return namespace, errors.New("gopcxmlda: ClientItemHandles must not be nil")
	}
	if namespace == "" {
		namespace = "ns0"
	}
	if *ClientRequestHandle == "" || len(*ClientItemHandles) == 0 {
		clientRequestHandle, clientItemHandles, err := GenerateClientHandles(itemCount)
		if err != nil {
			return namespace, err
		}
		if *ClientRequestHandle == "" {
			*ClientRequestHandle = clientRequestHandle
		}
		if len(*ClientItemHandles) == 0 {
			*ClientItemHandles = clientItemHandles
		}
	}
	if len(*ClientItemHandles) != itemCount {
		return namespace, fmt.Errorf("gopcxmlda: got %d ClientItemHandles for %d items, lengths must match",
			len(*ClientItemHandles), itemCount)
	}
	return namespace, nil
}

// localeID returns the Server's LocaleID. A nil Server has none; it is left for send to
// reject.
func (s *Server) localeID() string {
	if s == nil {
		return ""
	}
	return s.LocaleID
}

// withLocaleID returns options with the Server's LocaleID added, unless it is empty or
// options already has a "LocaleID" of its own. The caller's map is not modified. The
// server keeps no locale between calls, so each request has to ask for it.
func (s *Server) withLocaleID(options map[string]interface{}) map[string]interface{} {
	if s.localeID() == "" {
		return options
	}
	if _, ok := options["LocaleID"]; ok {
		return options
	}
	return mergeOptions(options, map[string]interface{}{"LocaleID": s.localeID()})
}

// GenerateClientHandles generates a random ClientRequestHandle and a specified number of ClientItemHandles.
//
// Parameters:
// - count (int): The number of ClientItemHandles to generate.
//
// Returns:
// - (string): A randomly generated ClientRequestHandle consisting of 16 random characters.
// - ([]string): A slice of ClientItemHandles, each uniquely suffixed with an index from 0 to count-1.
// - (error): An error if any issues occur during the generation of random bytes.
//
// Example:
//
//	 clientRequestHandle, clientItemHandles, err := GenerateClientHandles(5)
//	 if err != nil {
//		 log.Fatal(err)
//	 } else {
//		 // do something with the clientRequestHandle and clientItemHandles
//	 }
func GenerateClientHandles(count int) (string, []string, error) {
	// 16 random characters
	length := 16
	bBytes := make([]byte, (length*3+3)/4)
	_, err := rand.Read(bBytes)
	if err != nil {
		return "", nil, err
	}
	randomStr := base64.URLEncoding.EncodeToString(bBytes)
	clientRequestHandle := randomStr[:length]

	var clientItemHandles []string
	for i := 0; i < count; i++ {
		clientItemHandles = append(clientItemHandles, fmt.Sprintf("%sItem_%d", clientRequestHandle, i))
	}
	return clientRequestHandle, clientItemHandles, nil
}

// GetStatus gives back the status of an opc-xml-da server.
// It takes the ClientRequestHandle and namespace as parameters.
// If the namespace is empty, it defaults to "ns0".
// It returns the status of the client request as a TGetStatus struct and an error, if any.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - ClientRequestHandle (*string): The client request handle to use for the request.
// - namespace (string): The namespace to use for the request.
//
// Returns:
// - (TGetStatus): The status of the OPC-XML-DA Server as a TGetStatus struct.
// - (error): An error if any issues occur during the request.
//
// Example:
//
//		  _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//			 s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//	         var ClientRequestHandle string
//				response, err := s.GetStatus(context.Background(), &ClientRequestHandle, "")
//				if err != nil {
//					log.Fatal(err)
//				} else {
//					// do something with the response-object TGetStatus
//				}
func (s *Server) GetStatus(ctx context.Context, ClientRequestHandle *string, namespace string) (TGetStatus, error) {
	namespace, err := resolveRequestHandle(namespace, ClientRequestHandle)
	if err != nil {
		logError(err, "GetStatus")
		return TGetStatus{}, err
	}
	payload, err := buildGetStatusPayload(s, namespace, ClientRequestHandle)
	if err != nil {
		logError(err, "GetStatus")
		return TGetStatus{}, err
	}
	return doRequest[TGetStatus](ctx, s, payload, "GetStatus")
}

// Read reads items from the specified namespace using the given options.
// It takes the items, namespace, and options as parameters.
// It returns the read result and an error if any.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - items ([]TItem): The items to read from the server. Without any, an error is returned and nothing is sent.
// - ClientRequestHandle (*string): The client request handle to use for the request.
// - ClientItemHandles (*[]string): The client item handles to use for the request.
// - namespace (string): The namespace to use for the request.
// - options (map[string]interface{}): The options to use for the request.
//
// Request options:
//
// The keys of the options map are sent verbatim as attributes of the request's <Options>
// element (the exceptions are "MaxAge" of Read, see below, and "ReturnValuesOnReply" of
// Write, see there), apart from XML whitespace around a key, which is trimmed; a key that is
// empty then is left out, and two keys that are equal then are an error. So is a value that
// is nil or a nil pointer, slice, map, channel or function, even with a String method, and a
// slice, map, struct, pointer, channel or function without a text form of its own, such as a
// String method. The exception is the "MaxAge" of Read, for which only nil and a nil *int
// mean "not set". Otherwise only the form of keys and values is checked, see Server. The
// attributes of the specification's RequestOptions, case-sensitive, are: ReturnErrorText,
// ReturnDiagnosticInfo, ReturnItemTime, ReturnItemPath, ReturnItemName, RequestDeadline,
// ClientRequestHandle and LocaleID. A key that isn't one of them, e.g. "WaitTime",
// "ReturnAllItems", "ItemPath" or "ReqType", does not set the request attribute of that name;
// "ReturnValuesOnReply" does so for Write only. A RequestDeadline may be passed as a
// time.Time or a *time.Time; it is sent as an xsd:dateTime in UTC. A year outside 0 to 9999
// is an error.
//
// This applies to the options of Write, Subscribe and SubscriptionPolledRefresh as well.
// The ClientRequestHandle parameter always replaces a "ClientRequestHandle" key. A
// "LocaleID" key takes precedence over Server.LocaleID; it is sent even if it is empty,
// which asks for the invariant locale of the specification.
//
// Data freshness (MaxAge):
//
// A server may answer a Read from its cache. MaxAge is the specified way to bound how
// stale that value is allowed to be: it is the maximum age in milliseconds, and a
// MaxAge of 0 asks the server for the most accurate data available (a device read).
// Set it per item via TItem.MaxAge (see MaxAgeMillis / MaxAgeDevice), or for the whole
// item list via the MaxAgeOption ("MaxAge") key of the options map; an item's own value
// overrides the list-level one. Omitting it at both levels means the same as 0 per the
// specification, but leaves it to the server to actually implement that default.
//
// Returns:
// - (TRead): The read result as a TRead struct.
// - (error): An error if any issues occur during the request.
//
// Example:
//
//		  _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//			 s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//				items := []TItem{
//					{
//						ItemName: "My/Item",
//					},
//				}
//				options := map[string]interface{}{
//					"ReturnItemTime": true,
//					"ReturnItemPath": true,
//				}
//	         var ClientRequestHandle string
//	         var ClientItemHandles []string
//				response, err := s.Read(context.Background(), items, &ClientRequestHandle, &ClientItemHandles, "", options)
//				if err != nil {
//					log.Fatal(err)
//				} else {
//					// do something with the response-object TRead
//				}
func (s *Server) Read(ctx context.Context, items []TItem, ClientRequestHandle *string, ClientItemHandles *[]string,
	namespace string, options map[string]interface{}) (TRead, error) {
	namespace, err := resolveRequestAndItemHandles(namespace, ClientRequestHandle, ClientItemHandles, len(items))
	if err != nil {
		logError(err, "Read")
		return TRead{}, err
	}
	options, err = normalizeOptionKeys(options)
	if err != nil {
		logError(err, "Read")
		return TRead{}, err
	}
	payload, err := buildReadPayload(s, ClientRequestHandle, ClientItemHandles, namespace, items, options)
	if err != nil {
		logError(err, "Read")
		return TRead{}, err
	}
	return doRequest[TRead](ctx, s, payload, "Read")
}

// Browse sends a browse request to the server and returns the browse response.
// It takes the itemPath, namespace, and options as parameters.
// The starting element is identified by itemPath together with options.ItemName; if
// both are empty, the server browses the top level. If the server uses no paths, the
// ItemName alone identifies the element. Only one level is returned: to browse below an
// element, pass its ItemPath as itemPath and its ItemName as options.ItemName,
// unchanged.
//
// If the server truncated the result and sent a ContinuationPoint, repeat the call with
// the same arguments and options.ContinuationPoint set to it, as long as the response's
// ContinuationPoint is not empty.
//
// A server need not support continuation points. If the response's MoreElements is "true" or
// "1" while its ContinuationPoint is empty, the server left elements out and the result can't
// be continued: raise options.MaxElementsReturned (0 sets no limit) or narrow the filters.
//
// It returns the browse response and an error if any.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - itemPath (string): The ItemPath of the starting element (not its ItemName).
// - ClientRequestHandle (*string): The client request handle to use for the request.
// - namespace (string): The namespace to use for the request.
// - options (TBrowseOptions): The options to use for the request. An unknown BrowseFilter or a MaxElementsReturned that is negative or over math.MaxInt32 is an error, and nothing is sent.
//
// Returns:
// - (TBrowse): The browse response as a TBrowse struct.
// - (error): An error if any issues occur during the request.
//
// Example:
//
//		  _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//			 s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//	         var ClientRequestHandle string
//				response, err := s.Browse(context.Background(), "", &ClientRequestHandle, "", TBrowseOptions{ItemName: "My/Branch"})
//				if err != nil {
//					log.Fatal(err)
//				} else {
//					// do something with the response-object TBrowse
//				}
func (s *Server) Browse(ctx context.Context, itemPath string, ClientRequestHandle *string,
	namespace string, options TBrowseOptions) (TBrowse, error) {
	namespace, err := resolveRequestHandle(namespace, ClientRequestHandle)
	if err != nil {
		logError(err, "Browse")
		return TBrowse{}, err
	}
	payload, err := buildBrowsePayload(s, ClientRequestHandle, itemPath, namespace, options)
	if err != nil {
		logError(err, "Browse")
		return TBrowse{}, err
	}
	return doRequest[TBrowse](ctx, s, payload, "Browse")
}

// Write items to the specified namespace using the given options.
// It takes the items, namespace, and options as parameters.
// It returns the write result and an error if any.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - items ([]TItem): The items to write to the server. Without any, an error is returned and nothing is sent. Of each item, ItemPath, ItemName, Value and a ValueTypeQualifier of "date", "time" or "duration" are sent; see TItem. Value.Value must not be nil, even if Value.Type is set, and must be a slice if Value.Type is an ArrayOf* type. An empty Value.Type is inferred; the items are not modified.
// - ClientRequestHandle (*string): The client request handle to use for the request.
// - ClientItemHandles (*[]string): The client item handles to use for the request.
// - namespace (string): The namespace to use for the request.
// - options (map[string]interface{}): The options to use for the request, see Read. "ReturnValuesOnReply" is one of Write only, see below.
//
// The server is asked to read the items after the write and to return their values, unless the
// options map has the key "ReturnValuesOnReply" with false: ReturnValuesOnReply is then sent as
// false, and the returned items have no values. The key takes a bool or a string that is an
// xsd:boolean ("true", "false", "1" or "0", with or without XML whitespace around it). Any
// other value, also nil, is an error, and nothing is sent.
//
// With ReturnValuesOnReply true the specification says that the server returns E_WRITEONLY and
// a null value for a write-only item (section 3.4.1), so Write returns an *OpcResponseError
// naming that item although its value may have been written. The code is about returning the
// value: don't repeat the write because of it alone. With false no value is returned, so that
// this code is not to be expected.
//
// A number that doesn't fit its type, inferred or set, single value or array element, is an
// error, and nothing is sent. What is checked depends on the type:
//   - byte, short, int, long and their unsigned forms: a value of any Go type but a string whose
//     text is an integer, e.g. a Go integer or a *big.Int, has to be in range. A Go float, a
//     *big.Float and a *big.Rat also have to have such a text, so a fraction, an infinity and
//     NaN are errors.
//   - float: a finite Go float must not be beyond the range of float. Other types, e.g. a
//     *big.Float or *big.Int, are not checked.
//   - decimal: the text has to be a decimal literal, even that of a string.
//
// Everything else is sent in its text form unchecked, e.g. a string or a bool as int, or a type
// with a String method returning "1.5". A Go int or uint is inferred as int or unsignedInt,
// which are 32-bit; pass larger values as int64 or uint64 (long, unsignedLong).
//
// A time.Time is sent in its own zone, or in UTC if its zone offset is not a whole number of
// minutes; a date then keeps its day, and its offset is cut to minutes. A zone offset beyond 14
// hours is an error, as is a year outside 0 to 9999 unless it is sent as a time.
// A time.Duration or *time.Duration with the Value.Type "duration" is sent as an xsd:duration,
// e.g. "PT1H30M". So is one with the Value.Type "string" in an item whose ValueTypeQualifier
// is "duration"; with any other Value.Type, or as a string without that qualifier, it is sent
// in Go's form, e.g. "1h30m0s", which is an error for a decimal.
//
// A ValueTypeQualifier other than "date", "time" and "duration", with any prefix or none, is
// left out. The library sets none by itself, also not for a Value.Type of "date", "time" or
// "duration", which are sent as they are.
//
// Returns:
// - (TWrite): The write result as a TWrite struct.
// - (error): An error if any issues occur during the request.
//
// Example:
//
//		  _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//			 s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//			 items := []TItem{
//				{
//					ItemName: "My/Item",
//			 		Value: TValue{
//			 			Value: []int{0, 0, 0},
//			 		},
//			 	},
//				{
//					ItemName: "My/Item2",
//			 		Value: TValue{
//			 			Value: 1.234,
//			 		},
//			 	},
//			 }
//	      var ClientRequestHandle string
//	      var ClientItemHandles []string
//			 response, err := s.Write(context.Background(), items, &ClientRequestHandle, &ClientItemHandles, "", map[string]interface{}{})
//			 if err != nil {
//				log.Fatal(err)
//			 } else {
//			 	// do something with the response-object TWrite
//			 }
func (s *Server) Write(ctx context.Context, items []TItem, ClientRequestHandle *string, ClientItemHandles *[]string,
	namespace string, options map[string]interface{}) (TWrite, error) {
	namespace, err := resolveRequestAndItemHandles(namespace, ClientRequestHandle, ClientItemHandles, len(items))
	if err != nil {
		logError(err, "Write")
		return TWrite{}, err
	}
	options, err = normalizeOptionKeys(options)
	if err != nil {
		logError(err, "Write")
		return TWrite{}, err
	}
	payload, err := buildWritePayload(s, namespace, items, ClientRequestHandle, ClientItemHandles, options)
	if err != nil {
		logError(err, "Write")
		return TWrite{}, err
	}
	return doRequest[TWrite](ctx, s, payload, "Write")
}

// Subscribe subscribes a client to a set of items, enabling the client to receive updates about the items' states.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - items: A slice of TItem representing the items to be subscribed to. Without any, an error is returned and nothing is sent.
// - ClientRequestHandle: A pointer to a string representing the client request handle. If not provided, it will be generated.
// - ClientItemHandles: A pointer to a slice of strings representing the client item handles. If not provided, they will be generated.
// - namespace: A string representing the namespace. Defaults to "ns0" if not provided.
// - returnValuesOnReply: A boolean indicating whether to return values on reply.
// - subscriptionPingRate: The requested SubscriptionPingRate in milliseconds: how long the server should wait for a sign of life from the client before it may drop the subscription. 0 leaves it to the server.
// - options: A map of request options, see Read. Server.LocaleID is sent along unless the map has a "LocaleID" of its own.
//
// ClientItemHandles that you supply must be unique: a refresh usually returns only some of
// the items, and the handle is what identifies them (section 3.5.1). The library does not
// check this; the handles it generates are unique.
//
// Each item's Deadband, RequestedSamplingRate (in milliseconds) and EnableBuffering are
// always sent. A RequestedSamplingRate left at 0 therefore requests the fastest
// practical rate, not the server's default rate.
//
// If the server rejects an item, the call returns an *OpcResponseError along with the
// response. Check the response's ServerSubHandle in that case: it is empty if the server
// rejected all items and created no subscription. Otherwise the subscription exists for
// the remaining items, despite the error, and has to be canceled when it isn't used.
//
// subscriptionPingRate and each item's RequestedSamplingRate must not exceed
// math.MaxInt32, and each item's DeadBand must be between 0 and 100 (percent); otherwise
// an error is returned without contacting the server.
//
// Returns:
// - TSubscribe: The subscription object.
// - error: An error object if an error occurs.
//
// Example:
//
//		  _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//			 s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//			 items := []TItem{
//				 {
//					 ItemName: "My/Item",
//				 },
//			 }
//	  	 var ClientRequestHandle string
//	  	 var ClientItemHandles []string
//			 response, err := s.Subscribe(context.Background(), items, &ClientRequestHandle, &ClientItemHandles, "", false, 0, map[string]interface{}{})
//			 if response.Response.ServerSubHandle == "" {
//				 log.Fatal("no subscription was created: ", err)
//			 }
//			 if err != nil {
//				 log.Print(err) // some items were rejected, but the subscription exists
//			 }
//			 // do something with the response-object TSubscribe
func (s *Server) Subscribe(ctx context.Context, items []TItem, ClientRequestHandle *string, ClientItemHandles *[]string,
	namespace string, returnValuesOnReply bool, subscriptionPingRate uint,
	options map[string]interface{}) (TSubscribe, error) {
	namespace, err := resolveRequestAndItemHandles(namespace, ClientRequestHandle, ClientItemHandles, len(items))
	if err != nil {
		logError(err, "Subscribe")
		return TSubscribe{}, err
	}
	options, err = normalizeOptionKeys(options)
	if err != nil {
		logError(err, "Subscribe")
		return TSubscribe{}, err
	}
	payload, err := buildSubscribePayload(namespace, items, ClientRequestHandle, ClientItemHandles,
		returnValuesOnReply, subscriptionPingRate, s.withLocaleID(options))
	if err != nil {
		logError(err, "Subscribe")
		return TSubscribe{}, err
	}
	return doRequest[TSubscribe](ctx, s, payload, "Subscribe")
}

// SubscriptionCancel cancels a subscription on the server.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - serverSubHandle (string): The handle of the subscription to be canceled on the server (given by the server).
// - namespace (string): The namespace to be used. If empty, it defaults to "ns0".
// - ClientRequestHandle (*string): A pointer to a client request handle. If the value pointed to is empty, a new handle is generated.
//
// Returns:
// - (bool): True if the subscription cancellation was successful, false otherwise.
// - (error): An error object if an error occurred during the process, nil otherwise.
//
// Example:
//
//		    _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//	     s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//	     var ClientRequestHandle string
//			success, err := s.SubscriptionCancel(context.Background(), "subHandle123", "ns1", &ClientRequestHandle)
//			if err != nil {
//			    // Handle error
//			}
//			if success {
//			    // Handle successful cancellation
//			}
func (s *Server) SubscriptionCancel(ctx context.Context, serverSubHandle string, namespace string, ClientRequestHandle *string) (bool, error) {
	namespace, err := resolveRequestHandle(namespace, ClientRequestHandle)
	if err != nil {
		logError(err, "SubscriptionCancel")
		return false, err
	}
	payload, err := buildSubscriptionCancelPayload(serverSubHandle, namespace, ClientRequestHandle)
	if err != nil {
		logError(err, "SubscriptionCancel")
		return false, err
	}
	_, errReturn := doRequest[TSubscriptionCancel](ctx, s, payload, "SubscriptionCancel")
	return errReturn == nil, errReturn
}

// SubscriptionPolledRefresh is a method of the Server struct that refreshes a subscription
// by sending a polled refresh request to the server.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - serverSubHandle (string): The handle of the server subscription to refresh (given by the server). If it is empty, an error is returned and nothing is sent.
// - SubscriptionPingRate (uint): The hold offset in milliseconds. It is added to the time given by ServerTime to form the request's absolute HoldTime, before which the server does not return. Despite its name it is not the SubscriptionPingRate of Subscribe.
// - namespace (string): The namespace to be used for the subscription. If empty, defaults to "ns0".
// - ClientRequestHandle (*string): A pointer to a string representing the client request handle. If empty, a new handle will be generated.
// - options (map[string]interface{}): A map of request options, see Read. Server.LocaleID is sent along unless the map has a "LocaleID" of its own.
// - ServerTime (TServerTime): The time the hold offset is added to, normally the ReplyTime of the previous response; see TServerTime.
//
// The request always has a WaitTime of 500 ms, which the server additionally waits after
// the HoldTime while there are no changes, and ReturnAllItems false. The HTTP timeout must
// therefore be longer than the hold offset plus 500 ms plus the network round trip, or the
// call fails with a timeout. It is Server.Timeout (default 10 s) as of the first request,
// when the Client is created, or the Timeout of a Client you supplied; a deadline of ctx
// applies too.
//
// A HoldTime outside the years 0 to 9999, e.g. because of a huge hold offset, or a ServerTime
// with a zone offset beyond 14 hours, is an error, and nothing is sent.
//
// With the zero TServerTime{} the request has no HoldTime, and the server then ignores the
// WaitTime too: calls in a loop are not slowed down by the server.
//
// Returns:
// - TSubscriptionPolledRefresh: The response from the server containing the refreshed subscription details.
// - error: An error object if an error occurred during the process.
//
// Example:
//
//		  _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//			 s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//	      var ClientRequestHandle string
//	      // the ReplyTime of the Subscribe response or of the previous refresh
//	      var lastReplyTime time.Time
//			 response, err := s.SubscriptionPolledRefresh(context.Background(), "subHandle123", 1000, "ns1", &ClientRequestHandle, nil, TServerTime{ServerTime: lastReplyTime})
//			 if err != nil {
//				 log.Fatal(err)
//			 } else {
//				 // do something with the response-object TSubscriptionPolledRefresh
//			 }
func (s *Server) SubscriptionPolledRefresh(ctx context.Context, serverSubHandle string, SubscriptionPingRate uint, namespace string,
	ClientRequestHandle *string, options map[string]interface{}, ServerTime TServerTime) (TSubscriptionPolledRefresh, error) {
	namespace, err := resolveRequestHandle(namespace, ClientRequestHandle)
	if err != nil {
		logError(err, "SubscriptionPolledRefresh")
		return TSubscriptionPolledRefresh{}, err
	}
	options, err = normalizeOptionKeys(options)
	if err != nil {
		logError(err, "SubscriptionPolledRefresh")
		return TSubscriptionPolledRefresh{}, err
	}
	payload, err := buildSubscriptionPolledRefreshPayload(serverSubHandle, namespace, ClientRequestHandle,
		SubscriptionPingRate, s.withLocaleID(options), ServerTime)
	if err != nil {
		logError(err, "SubscriptionPolledRefresh")
		return TSubscriptionPolledRefresh{}, err
	}

	SPR, errReturn := doRequest[TSubscriptionPolledRefresh](ctx, s, payload, "SubscriptionPolledRefresh")
	// An empty or null <InvalidServerSubHandles> names no handle: the specification has null
	// parameters ignored (section 3.1.2).
	var handles []string
	for _, handle := range SPR.Response.InvalidServerSubHandles {
		if handle != "" {
			handles = append(handles, handle)
		}
	}
	SPR.Response.InvalidServerSubHandles = handles
	if len(handles) > 0 {
		errReturn = errors.Join(errReturn, &InvalidServerSubHandlesError{Handles: handles})
		logError(errReturn, "SubscriptionPolledRefresh")
	}
	return SPR, errReturn
}

// GetProperties is a method of the Server struct that retrieves the properties of a set of items from the server.
//
// Parameters:
// - ctx (context.Context): The context of the request.
// - items ([]TItem): A slice of TItem representing the items to retrieve properties for.
// - PropertyOptions (TPropertyOptions): The options for the properties request.
// - ClientRequestHandle (*string): A pointer to a string representing the client request handle. If empty, a new handle will be generated.
// - namespace (string): The namespace to be used for the request. If empty, defaults to "ns0".
//
// Returns:
// - TGetProperties: The response from the server containing the properties of the requested items.
// - error: An error object if an error occurred during the process.
//
// Example:
//
//		     _url, _ := url.Parse("http://opc-addr-or-IP.local:8080")
//			 s := Server{Url: _url, LocaleID: "en-US", Timeout: 10 * time.Second}
//			 items := []TItem{
//				 {
//					 ItemName: "My/Item",
//				 },
//			 }
//			 propertyOptions := TPropertyOptions{
//		 		ReturnAllProperties:  true,
//				ReturnPropertyValues: true,
//				ReturnErrorText:      true,
//			 }
//	      var ClientRequestHandle string
//			 response, err := s.GetProperties(context.Background(), items, propertyOptions, &ClientRequestHandle, "")
//			 if err != nil {
//				 log.Fatal(err)
//			 } else {
//				 // do something with the response-object TGetProperties
//			 }
func (s *Server) GetProperties(ctx context.Context, items []TItem, PropertyOptions TPropertyOptions,
	ClientRequestHandle *string, namespace string) (TGetProperties, error) {
	namespace, err := resolveRequestHandle(namespace, ClientRequestHandle)
	if err != nil {
		logError(err, "GetProperties")
		return TGetProperties{}, err
	}
	payload, err := buildGetPropertiesPayload(s, ClientRequestHandle, namespace, items, PropertyOptions)
	if err != nil {
		logError(err, "GetProperties")
		return TGetProperties{}, err
	}
	return doRequest[TGetProperties](ctx, s, payload, "GetProperties")
}
