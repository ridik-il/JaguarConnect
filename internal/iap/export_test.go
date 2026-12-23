package iap

import "time"

// SetNotifyInterval changes the notification period for a test.
func SetNotifyInterval(d time.Duration) (restore func()) {
	old := notifyInterval
	notifyInterval = d
	return func() { notifyInterval = old }
}

// SetSinceBoot replaces the clock that tells the time since boot.
func SetSinceBoot(f func() time.Duration) (restore func()) {
	old := sinceBoot
	sinceBoot = f
	return func() { sinceBoot = old }
}
