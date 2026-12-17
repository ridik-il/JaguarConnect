package iap

import (
	"github.com/oandrew/ipod"
	general "github.com/oandrew/ipod/lingo-general"
)

// lingoVersions lists the lingoes this bridge implements and the protocol
// versions it reports. Versions match Rockbox's iPod-side implementation
// (apps/iap/iap-core.c, lingo_versions). Display Remote is left out on
// purpose: its upstream handler only returns placeholder data.
var lingoVersions = map[uint8][2]uint8{
	ipod.LingoGeneralID:      {1, 9},
	ipod.LingoSimpleRemoteID: {1, 2},
	ipod.LingoExtRemoteID:    {1, 12},
	ipod.LingoDigitalAudioID: {1, 2},
}

// device answers the General lingo questions that oandrew/ipod's handler
// asks of the iPod it emulates.
type device struct {
	uiMode general.UIMode
}

var _ general.DeviceGeneral = (*device)(nil)

func (d *device) UIMode() general.UIMode     { return d.uiMode }
func (d *device) SetUIMode(m general.UIMode) { d.uiMode = m }
func (d *device) Name() string               { return "JaguarConnect" }
func (d *device) SerialNum() string          { return "JC0001" }
func (d *device) MaxPayload() uint16         { return 65535 }
func (d *device) SoftwareVersion() (uint8, uint8, uint8) {
	// Same as the upstream ipod-gadget client, known to work with at least
	// one car. [assumed: the Jaguar does not gate on this version]
	return 7, 1, 2
}

func (d *device) LingoProtocolVersion(lingo uint8) (uint8, uint8) {
	v := lingoVersions[lingo]
	return v[0], v[1]
}

// LingoOptions reports no optional features for any lingo, as Rockbox does
// (apps/iap/iap-lingo0.c, GetiPodOptionsForLingo): none are implemented.
func (d *device) LingoOptions(uint8) uint64 { return 0 }

func (d *device) PrefSettingID(uint8) uint8                  { return 0 }
func (d *device) SetPrefSettingID(uint8, uint8, bool)        {}
func (d *device) StartIDPS()                                 {}
func (d *device) EndIDPS(general.AccEndIDPSStatus)           {}
func (d *device) SetToken(general.FIDTokenValue) error       { return nil }
func (d *device) AccAuthCert([]byte)                         {}
func (d *device) SetEventNotificationMask(uint64)            {}
func (d *device) EventNotificationMask() uint64              { return 0 }
func (d *device) SupportedEventNotificationMask() uint64     { return 0 }
func (d *device) CancelCommand(lingo uint8, cmd, trx uint16) {}
