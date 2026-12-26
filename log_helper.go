package gopcxmlda

import (
	"fmt"
	"log"
)

// maxLogTextBytes limits the error text in a single log entry. Much of it can be chosen
// by the server, which could otherwise fill the log with entries as long as a response.
const maxLogTextBytes = 8 << 10

// logError writes err to the standard logger, shortened to maxLogTextBytes.
func logError(err error, function string) {
	if err == nil {
		return
	}
	text := err.Error()
	if len(text) > maxLogTextBytes {
		text = cutAtRune(text, maxLogTextBytes) + fmt.Sprintf("… (truncated, %d bytes)", len(text))
	}
	log.Printf("gopcxmlda error at %s: %s", function, text)
}
