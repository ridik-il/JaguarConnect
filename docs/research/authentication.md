# iAP authentication compatibility

Status: research, 2026-12-18. Nothing here has been tested in the car. Every Jaguar claim carries its evidence or the tag **unverified, test on hardware**.

Scope: JaguarConnect on a Raspberry Pi Zero 2 W, running ipod-gadget at `ece6b7b` and oandrew/ipod v0.2.0, presented as an iPod to a 2014 Jaguar XF (X250 facelift) over USB.

Out of scope: any way to bypass, spoof, replay, forge or emulate Apple authentication, including obtaining, salvaging, reusing or cloning authentication coprocessors, certificates or keys outside Apple's MFi licensing, and changing cryptographic checks. Where sources discuss such approaches, this document records only that they exist and their compatibility findings.

## Bottom line

- In iAP1 the head unit (accessory) normally proves itself to the iPod; our side only asks and acknowledges. ipod-gadget works with hosts that do only this ([README L78](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/README.md?plain=1#L78)).
- The reverse, the head unit asking the iPod for an Apple certificate and signature, cannot be answered. A head unit that requires it is a compatibility limit; no legitimate hardware option covers it (section 5).
- No public evidence says whether the XF's "Gen 2.1" infotainment asks the iPod to authenticate or speaks iAP2. Both are **unverified, test on hardware**. The 2026-12-22 trace answers both: look for General lingo `0x1A`/`0x1D` from the head unit, and for `FF 55 02 00 EE 10`.

## Terms

- **Head unit** / **accessory**: the Jaguar, the USB host. **iPod**: JaguarConnect, the USB device.
- Direction **accessory-to-ipod**: the head unit authenticates to the iPod. Normal.
- Direction **requested-by-host**: the head unit asks the iPod to prove that it is genuine.
- iAP1 packet: `55`, length, payload (lingo, command, data), checksum `(0x100 - (length + sum(payload))) & 0xFF`. Serial links add a `FF` sync byte ([ipodlinux wiki, nuxx.net archive](https://nuxx.net/wiki_archive/A/Apple_Accessory_Protocol)); USB HID traces have none ([ipod-gadget #19](https://github.com/oandrew/ipod-gadget/issues/19)).
- HID report: report ID, link-control byte (`00` complete, `02` first, `03` middle, `01` last), packet, zero padding ([hid/hid.go L15-L20](https://github.com/oandrew/ipod/blob/v0.2.0/hid/hid.go#L15-L20)).
- Traces: `<` from the head unit, `>` to it.

## 1. Authentication directions

IDs from [lingo-general/general.go L40-L57](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/general.go#L40-L57); senders and meaning from Rockbox [apps/iap/iap-lingo0.c L462-L953](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L462-L953) (GPL; read as evidence only).

| ID | Name | Sender | Direction |
|---|---|---|---|
| `0x13`; `0x38`, `0x39`, `0x3B` | IdentifyDeviceLingoes (lingoes, options, device ID); StartIDPS, SetFIDTokenValues, EndIDPS | head unit | identify; leads into accessory-to-ipod when option bits 1:0 ≠ 0 and device ID ≠ 0, or on EndIDPS "continue" |
| `0x14`, `0x16`, `0x17`, `0x19` | GetDevAuthenticationInfo, AckDevAuthenticationInfo, GetDevAuthenticationSignature (20-byte challenge, counter), AckDevAuthenticationStatus (`00` passed) | iPod | accessory-to-ipod |
| `0x15`, `0x18` | RetDevAuthenticationInfo (version, section, max section, cert data), RetDevAuthenticationSignature | head unit | accessory-to-ipod |
| `0x1A`, `0x1C`, `0x1D`, `0x1F` | GetiPodAuthenticationInfo, AckiPodAuthenticationInfo (status), GetiPodAuthenticationSignature (20-byte challenge, counter), AckiPodAuthenticationStatus (status); `00` is OK | head unit | requested-by-host |
| `0x1B`, `0x1E` | RetiPodAuthenticationInfo, RetiPodAuthenticationSignature | iPod | requested-by-host |

Option bits 1:0: `00` no authentication, `01` defer, `10` authenticate immediately ([L520-L523](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L520-L523)). Rockbox says `0x1A` and `0x1D` "cannot be implemented without posessing an Apple signed certificate and the corresponding private key" and answers both with ACK `0x02`, command failed ([L855-L877](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L855-L877), [L905-L927](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L905-L927); codes in [iap-core.h L41-L54](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-core.h#L41-L54)).

### oandrew/ipod v0.2.0

Accessory-to-ipod ([lingo-general/handler.go](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/handler.go)):

- IdentifyDeviceLingoes with device ID ≠ 0: ACK, then `0x14` ([L136-L141](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/handler.go#L136-L141)). The option bits are ignored; Rockbox requires both ([L565-L601](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L565-L601)). EndIDPS "continue" also leads to `0x14` ([L219-L225](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/handler.go#L219-L225)).
- `0x15` version ≥ 2: after the last section, `0x16 00` and `0x17` with an all-zero challenge and counter 0; JaguarConnect sends a random challenge and counter 1. The evidence is mixed: Rockbox ([iap-core.c](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-core.c), `AUST_CERTDONE`) and [libiap](https://github.com/mojyack/libiap/blob/ad06cdfc66f5db55d16b741df265269309105af3/src/iap/iap.c) start at 1 and the author of [ipod-gadget issue 36](https://github.com/oandrew/ipod-gadget/issues/36) thinks 0 is why a 2015 Mini did not answer, but the cars and accessories in about 30 posted captures did answer 0. Version 1: `0x16 00` only ([L144-L159](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/handler.go#L144-L159)).
- `0x18`: `0x19 00`, passed, without checking anything ([L168-L169](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/handler.go#L168-L169)). Rockbox does the same: "Here we could check the signature. Since we can't, just acknowledge" ([L826-L835](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L826-L835)). JaguarConnect leaves this unchanged.

Requested-by-host: the handler builds a `0x1B` (version 1.1, empty certificate) for `0x1A` and a `0x1E` holding the challenge copied back for `0x1D`; it ignores `0x1C` and `0x1F` ([L171-L184](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/handler.go#L171-L184)).

### What JaguarConnect sends

Measured on 2026-12-18 with `iap.Serve` on scratch copies of the repository and a test playing the head unit.

**Upstream handler alone** (scratch copy before `refuseIPodAuth`): `0x1A` produced no bytes, only the log `encode 0x00,0x1b: … some values are not fixed-sized in type *general.RetiPodAuthenticationInfo`. The type has a `[]byte` field and no `MarshalBinary`, so `binary.Write` fails ([general.go L327-L333](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/general.go#L327-L333), [cmd.go L106-L117](https://github.com/oandrew/ipod/blob/v0.2.0/cmd.go#L106-L117)). `0x1D` produced `> 55 16 00 1E <challenge> FA`, made-up data in a signature field. ARCHITECTURE.md line 90 (at `HEAD`, 0af4061) still says `0x1A` "answers certificate version 1.1 with no certificate data". That text was stale against the code: upstream never sent it, and `HEAD` already answers with `refuseIPodAuth`.

**Current code** (`internal/iap/session.go`):

| Head unit sends | App sends | App log |
|---|---|---|
| `0x1A` | `> 01 00 55 04 00 02 02 1A DE …` (General ACK `0x02`) | `auth ipod-certificate requested-by-host: unsupported (ACK 0x02)` |
| `0x1D` | `> 01 00 55 04 00 02 02 1D DB …` | `auth ipod-signature requested-by-host: unsupported (ACK 0x02)` |
| `0x1C` / `0x1F` with status `01` | nothing | `auth ipod-certificate requested-by-host: rejected (status 0x01)` / `auth ipod-status requested-by-host: rejected (status 0x01)` |
| status `00` | nothing | `… accepted (status 0x00)` |

Before the accessory has authenticated, Rockbox answers `0x07` instead (`CHECKAUTH`, [L40-L47](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L40-L47)); JaguarConnect does not track that state. What a real iPod sends is not documented publicly.

Accessory-to-ipod, current code (identify packet as sent by a 2011 Nissan Rogue, [#11](https://github.com/oandrew/ipod-gadget/issues/11); `AA BB` and `CC DD` are placeholders, not credentials):

```
< 08 00 55 0E 00 13 00 00 04 11 00 00 00 02 00 00 02 00 C6 00 00   options 2, device ID 0x200
> 01 00 55 04 00 02 00 13 E7 …       ACK            log: auth accessory-certificate accessory-to-ipod: requested
> 01 00 55 02 00 14 EA …             GetDevAuthenticationInfo
< 07 00 55 08 00 15 02 00 00 00 AA BB 7C 00 00                       log: … received section 0/0, version 2.0
> 01 00 55 03 00 16 00 E7 …          AckDevAuthenticationInfo         log: auth accessory-signature accessory-to-ipod: requested
> 04 00 55 17 00 17 00 … 00 01 D1 …  GetDevAuthenticationSignature, zero challenge, counter 1
< 05 00 55 04 00 18 CC DD 3B                                         log: auth accessory-signature accessory-to-ipod: received
> 01 00 55 03 00 19 00 E4 …          AckDevAuthenticationStatus 00   log: auth accessory-status accessory-to-ipod: sent passed (not verified)
> 01 00 55 02 0A 02 F2 …             Digital Audio GetAccSampleRateCaps   log: digital audio: requested
```

The 2014 Jaguar XF (first trace, 2026-12-22) sends its certificate in eight sections, each acknowledged with `00 02 00 15`, and between the challenge and its signature asks lingo versions (`00 0F 00`, then `00 0F 03`). The sample rates are asked for only after `00 19`.

## 2. Does the XF X250 facelift require iPod authentication?

No evidence either way. **Unverified, test on hardware.**

- Jaguar calls the 2012–2013 XF system "Gen 2.1" infotainment ([SSM "New Generation 2.1 Systems"](https://static.nhtsa.gov/odi/tsbs/2013/SB-10064921-0699.pdf)); an October 2014 bulletin still lists XF X250 under "Gen 2.1 Touch screen display recovery" ([SSM71803](https://static.nhtsa.gov/odi/tsbs/2014/MC-10226626-9999.pdf)). [assumed: a 2014 XF has Gen 2.1; confirm in the car.] No source names the supplier; "Harman" and "Denso" are unconfirmed.
- Apple devices connect through the "Media Hub USB cable", which disables Bluetooth audio on 13MY cars ([TSB 6-196NAS](https://static.nhtsa.gov/odi/tsbs/2013/MC-10214658-9999.pdf)); their playback goes to the Audio Control Module ([SSM64857](https://static.nhtsa.gov/odi/tsbs/2014/SB-10096045-1020.pdf)). [assumed: digital USB audio, the path ipod-gadget provides.]
- Handbook: "iPod Classic, iPod Touch, iPhone and iPod Nano are supported - full functionality for older devices cannot be guaranteed"; iPod mode offers Browse, Repeat and Shuffle; it speaks of an "approved iPod" ([p. 113](https://www.manuals.co.uk/jaguar/xf-2014/manual?p=113), [p. 115-117](https://www.manuals.co.uk/jaguar/xf-2014/manual?p=117)). Nothing about authentication.
- No report of an emulated iPod on this car was found. Owner forum threads ([jaguarownersclub 11534](https://www.jaguarownersclub.com/forums/topic/11534-iphone-compatability)) returned HTTP 403.

Neither "approved iPod" nor the device list shows a cryptographic check of the iPod. In iAP1 the accessory authenticates itself to the iPod, which alone would explain "approved". [assumed]

## 3. iAP2

No evidence that Gen 2.1 speaks iAP2. **Unverified, test on hardware.** [assumed: the iPod Classic and Nano that the handbook lists speak iAP1 only, so the unit must accept iAP1.]

An iAP2 host sends `FF 55 02 00 EE 10` about once a second until the device echoes it; anything else means "IAP2 not supported" ([wiomoc/iap2 link_layer.py L103, L279-L283, L292-L297](https://github.com/wiomoc/iap2/blob/master/iap2/link_layer.py#L103); no licence, read only). A McLaren 720S head unit sent exactly this to ipod-gadget's iAP1 client and showed "UNSUPPORTED DEVICE" ([Adam Bell](https://blog.adambell.ca/posts/20250116-McLarens-And-CarPlay/)).

As iAP1 the bytes are a valid packet, General command `0xEE`. The app answers ACK `0x04`, as Rockbox does for unknown General commands ([L1199-L1205](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L1199-L1205)), and never echoes. A real iAP1 iPod's answer is undocumented. The host should then fall back to iAP1 or give up [assumed]; one that sends only the detect is iAP2-only and out of reach.

## 4. Comparable head units

| Head unit | Result | Cause given | Source |
|---|---|---|---|
| Honda Accord; 2009 Honda Civic | works after client fixes | audio stopped after ~30 s | [#15](https://github.com/oandrew/ipod-gadget/issues/15) |
| Mitsubishi Mirage / Space Star | works with `swap_configs=1` | not detected without it | [#17](https://github.com/oandrew/ipod-gadget/issues/17) |
| Car, unnamed | works after client fix | stalled after the IdentifyDeviceLingoes ACK | [#19](https://github.com/oandrew/ipod-gadget/issues/19) |
| 2015 Mini Cooper F56 basic radio | works with a fork | handshake completed after changing the `0x17` counter from 0 to 1; empty database replies needed | [#36](https://github.com/oandrew/ipod-gadget/issues/36) |
| McLaren 720S (JVC Kenwood) | fails with ipod-gadget's iAP1 client; works with Bell's own iAP2 device-side code on ipod-gadget's kernel module | iAP2-only host | [Adam Bell](https://blog.adambell.ca/posts/20250116-McLarens-And-CarPlay/) |
| Kenwood aftermarket single-DIN | works with Bell's iAP2 code "out of the box"; ipod-gadget's client not tried | — | same |
| 2015 Acura TLX | fails, "unsupported" | enumerates, reads the HID descriptor, never sends iAP; cause unknown | [#33](https://github.com/oandrew/ipod-gadget/issues/33) |
| 2015 Volvo V70; 2015 Volvo V60 | fails, "unreadable" | no iAP bytes; cause unknown | [#24](https://github.com/oandrew/ipod-gadget/issues/24), [ipod #2](https://github.com/oandrew/ipod/issues/2) |
| 2011 Nissan Murano / Rogue | fails at "Reading file…" | host requested authentication and waited; the client of the time sent no `0x14`. Unresolved | [#11](https://github.com/oandrew/ipod-gadget/issues/11) |
| 2012 Suzuki Swift | fails, "error 1" | `RetDevAuthenticationInfo` too short to decode | [#7](https://github.com/oandrew/ipod-gadget/issues/7) |
| 2011 Toyota Prius | fails, "unable to read" | host requested authentication, got no `0x14`, went on to Extended Remote and stalled after ReturnPlayStatus | [#13](https://github.com/oandrew/ipod-gadget/issues/13) |
| Subaru BRZ, Opel CD 500, BMW E90, Ford MyFord Touch | fails | unknown | [ipod #8](https://github.com/oandrew/ipod/issues/8), [ipod #10](https://github.com/oandrew/ipod/issues/10), [#23](https://github.com/oandrew/ipod-gadget/issues/23), [#1](https://github.com/oandrew/ipod-gadget/issues/1) |

No report shows a head unit sending `0x1A` or `0x1D`. None covers a Jaguar or Land Rover.

[twinn1013/bt2iap](https://github.com/twinn1013/bt2iap) (`6369c96`, no licence) targets a Mitsubishi Outlander MMCS with the same stack and holds no hardware result. Its `docs/iap-auth-deep-dive.md` discusses out-of-scope approaches, not reproduced here. It expects dmesg lines such as "iap0: Authentication failed" that the ipod-gadget kernel sources do not contain (iAP authentication runs in user space), and reads #17 as an authentication case although #17 ends as a configuration error.

## 5. Legitimate hardware-assisted options

The only legitimate route is Apple's MFi Program ([mfi.apple.com, How It Works](https://mfi.apple.com/en/how-it-works.html)): specifications, components (including "Authentication coprocessors" and iAP2) and certification for "electronic accessories that connect to Apple products". "Companies and organizations are eligible to apply"; individuals are not listed.

It does not apply here. MFi equips an accessory to prove itself to an Apple device; JaguarConnect is the device. A head unit that asks the iPod to authenticate wants proof of Apple hardware, which the public MFi page does not offer. [assumed: MFi terms are under NDA; only the public page was read.] If the car requires it, record it in COMPATIBILITY.md and stop.

## 6. USB identification

ipod-gadget at `ece6b7b`, compared with the real-device dump in its `doc/`:

| Item | ipod-gadget | Real device |
|---|---|---|
| VID / PID | `05AC` / `1297`, iPhone 4 ([ipod.h L1-L2](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod.h#L1-L2)) | `05AC` / `12AB` |
| Strings | empty ([ipod.h L5-L7](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod.h#L5-L7)) | "Apple Inc.", "iPad", configuration "iPod USB Interface" ([dump L13-L24](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/doc/ipod-usb-interface-real.txt#L13-L24)) |
| Configurations | #1 "PTP" (mass storage, no medium), #2 "iPod interface" ([ipod_gadget.c L64-L110](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod_gadget.c#L64-L110)) | four; iPod interface is #2 |

Parameters ([ipod_gadget.c L14-L28](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod_gadget.c#L14-L28)):

- `swap_configs=1` makes the iPod configuration #1, for hosts that only select the first configuration and see only mass storage ([README L50-L51](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/README.md?plain=1#L50-L51)); the Mitsubishi in #17 needed it.
- `product_id` picks another Apple product ID from [doc/apple-usb.ids](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/doc/apple-usb.ids), for hosts that accept only listed models. Whether the XF filters by PID is **unverified**. Upstream answers RequestiPodModelNum with iPhone 4 `MC676` ([handler.go L123-L128](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-general/handler.go#L123-L128)), matching the default PID.
- `only_ipod` and `disable_audio` drop the PTP configuration or the audio interface.

HID ([ipod.h L196-L276](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod.h#L196-L276)): vendor page `0xFF00`. Report IDs 1–4 are Input (iPod→host), 12, 14, 20, 63 bytes; IDs 5–9 are Output (host→iPod), 8, 10, 14, 20, 63 bytes; sizes include the link-control byte. One 64-byte interrupt IN endpoint. Host reports arrive as SET_REPORT on ep0; vendor request `0x40` is accepted too ([ipod_hid.c L309-L365](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod_hid.c#L309-L365)). [assumed: `0x40` with `0x01F4` is a charging-current request; seen in #24 and #33.] A wrong descriptor once made hosts hang after `GetDevAuthenticationInfo` (fixed 03/2020, [oandrew/ipod README](https://github.com/oandrew/ipod/blob/v0.2.0/README.md)). The app's decoder accepts any ID 1–9, since `hid.DefaultReportDefs` lists all nine ([report_def.go L38-L49](https://github.com/oandrew/ipod/blob/v0.2.0/hid/report_def.go#L38-L49)), and writes with IDs 1–4.

UAC1 ([ipod.h L47-L126](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod.h#L47-L126)): input terminal `0x0201`, USB streaming terminal `0x0101`, stereo 16-bit, nine rates 8–48 kHz advertised; ALSA accepts 44.1 kHz only ([ipod_audio.c L70-L82](https://github.com/oandrew/ipod-gadget/blob/ece6b7b0b29dacb7be0cf9f6436fc390892969e8/gadget/ipod_audio.c#L70-L82)). Audio starts through the Digital Audio lingo, not through authentication.

## 7. Rejection versus incomplete negotiation

Rejection needs the head unit to have asked the iPod to authenticate. On the accessory-to-ipod side JaguarConnect is the verifier and always answers "passed", so no rejection can come from there.

After ACK `0x02` the head unit has no `0x1B` or `0x1E` to acknowledge, so a non-zero `0x1C`/`0x1F` will be rare. The practical signal is S7 or S8 appearing at all: if the head unit asks and the session then stalls or disconnects, iPod authentication is the most likely cause. Without S7/S8, a stall is incomplete negotiation.

| # | Stage | Evidence | Logged today | If it stalls here |
|---|---|---|---|---|
| S0 | usb-configured | UDC `configured`; dmesg "new address" | link field `configured` only | none: cabling, power, `dwc2`, charge-only port |
| S1 | hid-descriptor | dmesg `get hid descriptor`; vendor `40.40` | dmesg only | no S1: try `swap_configs=1`, then `product_id` |
| S2 | iap-first-report | first `<` trace line | `iAP communication established` (first decoded command) | S1 without S2: host never starts iAP (#24, #33); cause unknown, not authentication |
| S2x | iap2-detect | `< … FF 55 02 00 EE 10` | `protocol iap2-detect requested-by-host: unsupported (ACK 0x04)` | repeats: iAP2-only host; record and stop |
| S3 | identify | `< 00 13`, `< 00 38`…`00 3B`, or legacy `< 00 01` | `head unit identified (lingoes 0x…)`, `head unit started IDPS` (options and device ID not logged) | repeated identify: compare option bits with section 1 (#11) |
| S4 | accessory-certificate | `> 00 14`, `< 00 15`, `> 00 16 00` | `auth accessory-certificate accessory-to-ipod: requested` / `received section n/m, version x.y` | no or undecodable `0x15`: host or transport problem (#7; 03/2020 descriptor fix) |
| S5 | accessory-signature | `> 00 17`, `< 00 18` | `auth accessory-signature accessory-to-ipod: requested` / `received` | no `0x18`: host did not sign; one fork needed counter 1 (#36) |
| S6 | accessory-status | `> 00 19 00` | `auth accessory-status accessory-to-ipod: sent passed (not verified)` | — |
| S7 | ipod-certificate | `< 00 1A`, `> 00 02 02 1A`, maybe `< 00 1C xx` | `auth ipod-certificate requested-by-host: unsupported (ACK 0x02)`, then `accepted`/`rejected (status 0xNN)`; after 10 s without progress `stall after ipod-certificate requested-by-host for 10s` (implemented) | stall or disconnect: probably rejected; record and stop |
| S8 | ipod-signature | `< 00 1D …`, `> 00 02 02 1D`, maybe `< 00 1F xx` | `auth ipod-signature requested-by-host: unsupported (ACK 0x02)`; status as `auth ipod-status requested-by-host: …` | as S7 |
| S9 | lingo-setup | `< 00 0F`, `< 00 4B`, `< 00 05` | `head unit entered extended mode` | a command answered wrongly; look for `dropping command` (#21) |
| S10 | ext-remote | first `< 04 00 xx` | command lines only (e.g. `play`, `play status notifications mask …`) | as S9 (#13) |
| S11 | digital-audio | `> 0A 02`, `< 0A 03`, `> 0A 04` (44100), `< 0A 00` ([lingo-audio/handler.go L18-L28](https://github.com/oandrew/ipod/blob/v0.2.0/lingo-audio/handler.go#L18-L28)) | `digital audio: …` (ARCHITECTURE.md, Digital audio negotiation) | audio path, not authentication |
| S12 | audio-streaming | `hw_ptr` moving | link field `audioStreaming` only | `ipod_audio`, BlueALSA |

S7/S8 may come at any point after S3. S4–S6 appear only when the host asks for authentication or ends IDPS with "continue". A disconnect after any `auth` line is logged as `auth <stage> <direction>: host disconnected <duration> after <result>`.

Implemented: `stall after <stage> <direction> for 10s`, logged once when a session stays at its last `auth` step for 10 s without lingo setup (`00 0F`, `00 4B`, `00 05`) or any non-General command (`TestStallAfterAuthenticationIsLoggedOnce`, `TestNoStallPastAuthentication`). [assumed: 10 s; tune after the car test.] Not implemented: a generic `stage <name>` line per stage.

## Spec for diagnostics and tests

Log format, from `internal/iap/session.go`: `auth <stage> <direction>: <result>`. Directions: `accessory-to-ipod`, `requested-by-host`. Stages: `accessory-certificate`, `accessory-signature`, `accessory-status`, `ipod-certificate`, `ipod-signature`, `ipod-status`.

Vectors use Output report IDs 5–9 for head-unit frames, as the descriptor defines and real hosts send (#19 shows ID `08`); the app answers in IDs 1–4. The repository's `report` helper uses IDs 1–4 for both directions, which the decoder also accepts. Expected bytes come from the test's own `pkt` helper, built from the Rockbox packet layouts. Neither Rockbox nor the ipodlinux wiki describes transaction IDs. For the transaction-ID vector (1c) the layout is oandrew/ipod's: the 2-byte transaction follows the command ID ([cmd.go L98-L100](https://github.com/oandrew/ipod/blob/v0.2.0/cmd.go#L98-L100)) and a reply copies the request's transaction ([cmd.go L183](https://github.com/oandrew/ipod/blob/v0.2.0/cmd.go#L183)). All vectors below were checked against the current code.

### Test 1: authentication required

The app must answer with a documented failure, never with certificate or signature bytes ([Rockbox L855-L927](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L855-L927)).

| Step | Head unit sends | App sends | Log |
|---|---|---|---|
| 1a | `05 00 55 02 00 1A E4 00 00` | `01 00 55 04 00 02 02 1A DE 00 00 00 00` | `auth ipod-certificate requested-by-host: unsupported (ACK 0x02)` |
| 1b | `09 00 55 17 00 1D 01 02 … 14 01 F9` + padding to 63 bytes | `01 00 55 04 00 02 02 1D DB 00 00 00 00` | `auth ipod-signature requested-by-host: unsupported (ACK 0x02)` |
| 1c | `05 00 55 04 00 38 00 01 C3`, then `05 00 55 04 00 1A 00 02 E0` | `01 00 55 06 00 02 00 01 00 38 BF 00 00`, then `01 00 55 06 00 02 00 02 02 1A DA 00 00` | `head unit started IDPS`, then as 1a |

Assert that no packet with command `0x1B` or `0x1E` is ever written. Uncertain: a real iPod's status code (section 1).

### Test 2: authentication rejected

| Step | Head unit sends | App sends | Log |
|---|---|---|---|
| 2a | 1a, then `05 00 55 03 00 1C 01 E0 00` | nothing | `auth ipod-certificate requested-by-host: rejected (status 0x01)` |
| 2b | 1b, then `05 00 55 03 00 1F 01 DD 00` | nothing ([Rockbox L934-L953](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-lingo0.c#L934-L953)) | `auth ipod-status requested-by-host: rejected (status 0x01)` |
| 2c | 1a, then the UDC state becomes `not attached` | nothing | `auth ipod-certificate requested-by-host: host disconnected <duration> after unsupported (ACK 0x02)` (measured: `800ms`) |

Uncertain: only `0x00` is documented as OK; `0x01` stands for any non-zero status [assumed]. 2c uses the UDC state because a USB disconnect gives no EOF on `/dev/iap0`; the check runs on the 500 ms notification tick, so assert the prefix, not the duration.

### Test 3: unsupported protocol

| Step | Head unit sends | App sends | Log |
|---|---|---|---|
| 3a | `05 00 FF 55 02 00 EE 10 00` (iAP2 detect) | `01 00 55 04 00 02 04 EE 08 00 00 00 00`; never the detect bytes | `dropping command 00 EE: ipod.Command unmarshal: unknown cmd 0x00,0xee`, then `protocol iap2-detect requested-by-host: unsupported (ACK 0x04)` |
| 3b | `05 00 55 02 06 01 F7 00 00` (lingo 0x06) | nothing ([Rockbox iap-core.c L2121-L2135](https://github.com/Rockbox/rockbox/blob/a9feb003a02c0a5cfd23de3c4e8e934650400256/apps/iap/iap-core.c#L2121-L2135)) | `dropping command 06 01: ipod.Command unmarshal: unknown cmd 0x06,0x01`, then `protocol lingo 0x06 cmd 0x01: unsupported (no reply)` |

Neither step may set `iapActive`. Uncertain: how an iAP2 host wraps the detect in a HID report, and a real iAP1 iPod's answer.

## Sources not read

- wiomoc.de blog post on iAP2 (robots.txt disallows fetching); its code was read instead.
- jaguarownersclub.com threads (HTTP 403).
- Trace attachments in ipod-gadget issues #15, #23, #25.
- Apple's iAP1 and iAP2 specifications (MFi members only).
- The jaguar.com compatible-device list the handbook refers to.
