package engine

// Internal object slots (ant common.h ANT_INTERNAL_SLOT_LIST). These are
// engine-private per-object fields stored outside the shape's named-property
// space (in the object's extra-slot sidecar). Only the engine-core slots are
// modeled here; ant's large host-module slot set (fs/http/worker/…) is out of
// scope. The concrete numeric values are internal to goant.
type internalSlot uint8

const (
	slotNone internalSlot = iota
	slotAsync
	slotCode
	slotCodeLen
	slotCFunc
	slotCoro
	slotProto
	slotFuncProto
	slotAsyncProto
	slotGeneratorProto
	slotAsyncGeneratorProto
	slotAux
	slotTargetFunc
	slotBoundThis
	slotBoundArgs
	slotModuleCtx
	slotMap
	slotSet
	slotPrimitive
	slotProxyRef
	slotBrand
	slotPrivateElements
	slotData
	slotCtor
	slotDefault
	slotErrorBrand
	slotErrType
	slotStrictArgs
	slotIterState
	slotEntries
	slotSettled
	slotRegexpFlagsMask
	slotRegexpFlagsString
	slotRegexpNamedGroups
	slotRegexpResultGroups
	slotRegexpGroupsCache
	slotMatchallRx
	slotMatchallStr
	slotMatchallDone
	slotRawJSON           // a JSON.rawJSON object's [[RawJSON]] text (a String)
	slotImmutableBuffer   // marks an ArrayBuffer's [[ArrayBufferIsImmutable]] slot
	slotModuleSourceClass // a module source object's [[ModuleSourceClassName]] (a String)
	slotWeakRefTarget     // a WeakRef's [[WeakRefTarget]] (also its brand)
	slotErrorFrames       // an error's captured call sites (an Array of CallSite)
	slotCallSite          // one CallSite's fields (an Array; see builtin_error_stack.go)
	slotIntlLocale        // an Intl service's resolved locale tag (a String)
	slotIntlTimeZone      // a DateTimeFormat's [[TimeZone]] identifier (a String)
	slotLocaleTag         // an Intl.Locale's [[Locale]] tag (a String), also its brand
	slotIntlPluralOpts    // a PluralRules' type and digit options (a String; see builtin_intl_plural.go)
	slotIntlCollatorOpts  // a Collator's resolved options (a String; see builtin_intl_collator.go)
	slotIntlNumberOpts    // a NumberFormat's resolved options (a String; see builtin_intl_number.go)
	slotIntlListOpts      // a ListFormat's resolved options (a String; see builtin_intl_list.go)
	slotIntlRelTimeOpts   // a RelativeTimeFormat's resolved options (a String)
	slotIntlDisplayOpts   // a DisplayNames' resolved options (a String)
	slotIntlSegmenterOpts // a Segmenter's resolved options (a String)
	slotSegmentsInput     // a Segments object's string
	slotSegmentsOpts      // a Segments/Segment-iterator's segmenter options
	slotSegIterPos        // a Segment iterator's position, in code units
	slotIntlDurationOpts  // a DurationFormat's resolved options (a String)
	slotIntlDateTimeOpts  // a DateTimeFormat's resolved options (a String)
	// The [[Iterated]] record of an Iterator.from wrapper: the iterator, and the
	// next method read from it once.
	slotIterated
	slotIteratedNext
	// slotIntrinsicIndex marks an intrinsic prototype with its position in
	// Runtime.intrinsicProtos, which is the same in every realm. It is how
	// GetPrototypeFromConstructor finds the counterpart belonging to
	// new.target's realm.
	slotIntrinsicIndex
	// A Temporal object's payload. slotTemporalKind is its brand and says which
	// of the eight it is; the numbered slots hold whatever that one needs (see
	// builtin_temporal.go), which is at most a duration's ten fields.
	slotTemporalKind
	slotTemporalCalendar
	slotTemporalTimeZone
	slotTemporal0
	slotTemporal1
	slotTemporal2
	slotTemporal3
	slotTemporal4
	slotTemporal5
	slotTemporal6
	slotTemporal7
	slotTemporal8
	slotTemporal9
	slotMax = 255
)

// brand ids for object internal-class checks (ant BRAND_*).
const brandNone = -1
