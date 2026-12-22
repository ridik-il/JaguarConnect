package iap

import "time"

// SetNotifyInterval changes the notification period for a test.
func SetNotifyInterval(d time.Duration) (restore func()) {
	old := notifyInterval
	notifyInterval = d
	return func() { notifyInterval = old }
}
