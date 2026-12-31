// Package limits holds every numeric limit of the program as a named constant,
// so a bound is chosen once, with its reason, and not scattered as a literal.
package limits

import "time"

const (
	// How close a document has to be to a search, as a cosine, to count as
	// close in meaning, by the model that made the vectors. Measured on short
	// made-up papers; longer papers score lower, so these may have to come down.
	MeaningFloorSmall = 0.30 // text-embedding-3-small
	MeaningFloorLarge = 0.30 // text-embedding-3-large
	// MeaningQuoteFloor is how close a sentence has to be, by itself, to be
	// quoted.
	MeaningQuoteFloor = 0.35
	// PassageLetters caps a quoted sentence, and MaxPassages the sentences kept
	// of one document.
	PassageLetters = 160
	MaxPassages    = 300
	// MaxUploadBytes caps one uploaded file; it bounds disk use and the memory
	// a request can pin.
	MaxUploadBytes = 100 << 20
	// MaxUnlockedBytes caps the copy of a PDF without its password, which can
	// come out larger than the file it was made from.
	MaxUnlockedBytes = 2 * MaxUploadBytes
	// MinFreeDiskBytes is kept free beside an upload, so that storing files cannot
	// leave the database without room to write.
	MinFreeDiskBytes = 1 << 30
	// MaxUploadsAtOnce caps uploads by link running together, each of which holds
	// disk and memory until it ends.
	MaxUploadsAtOnce = 8
	// MaxUploadsPerPerson is one person's share of them.
	MaxUploadsPerPerson = 4
	// MaxFileNameBytes caps the file name a caller may send; the stored name is
	// cut shorter.
	MaxFileNameBytes = 1024
	// UploadGrace and UploadBytesPerSecond give one upload its time: the grace,
	// and then what its size needs at that speed.
	UploadGrace          = 30 * time.Second
	UploadBytesPerSecond = 256 << 10
	// DropReadDeadline is how long an upload link request may take to send before
	// it has claimed a link, so that an unknown sender cannot hold a connection.
	DropReadDeadline = 10 * time.Second
	// MaxPages caps pages per document so a huge PDF cannot run OCR for hours.
	MaxPages = 500
	// MaxPageTextBytes caps the text layer kept of one page: a page set solid in
	// 4 point type holds 55 KB, and a small file can claim a megabyte a page.
	MaxPageTextBytes = 256 << 10
	// MaxDocumentTextBytes caps the text kept of a whole document. A book of 1,000
	// pages holds about 3 MB, and every one of MaxPages may still hold 16 KB, five
	// dense printed pages.
	MaxDocumentTextBytes = 8 << 20
	// MaxImagePixels caps decoded image size (width x height); a decoded image
	// costs about 4 bytes a pixel, which must fit the container's memory.
	MaxImagePixels = 25_000_000
	// MaxBaselineJPEGPixels is the cap for a baseline JPEG: a colour photo decodes
	// to at most 3 bytes a pixel with no working buffers beside it. An RGB
	// one takes more than twice that, the worst peak the memory limit must allow.
	MaxBaselineJPEGPixels = 50_000_000
	// HEICMemory is what the HEIC decoder may use beside the picture it returns:
	// a photo of MaxImagePixels, turned upright, takes about 300 MB.
	HEICMemory = 400 << 20
	// MaxHEICBytes caps a HEIC file, which the decoder copies three times: a photo
	// of MaxImagePixels straight from a phone is 5 to 10 MB.
	MaxHEICBytes = 32 << 20
	// PageRenderLongSide is the long side in pixels of a rendered page image:
	// legible for OCR while keeping provider payloads small.
	PageRenderLongSide = 1600
	// PageTallWidth and PageTallLargeWidth are the widths a page too tall for
	// that long side is shown at, plain and zoomed.
	PageTallWidth      = 1130
	PageTallLargeWidth = 1600
	// PageLargePixels caps a zoomed or tall page: 8 MP is about 32 MB decoded,
	// in the server and in the browser.
	PageLargePixels = 8_000_000
	// ThumbWidth covers the widest tile of the grid, a phone's two columns, at
	// three device pixels to one of CSS.
	ThumbWidth = 480
	// MaxPageSlices caps the pieces a tall page is cut into for reading, so one
	// page cannot cost unbounded AI calls.
	MaxPageSlices = 12
	// OCRPagesPerCall is how many page images go into one OCR request.
	OCRPagesPerCall = 4
	// OCRBytesPerCall caps the image bytes in one OCR request, under provider
	// request limits.
	OCRBytesPerCall = 8 << 20

	// HeldMailMaxBytes caps one held message, save an allowed sender's that failed
	// the sender check, was not passed by the virus check or could not be filed.
	HeldMailMaxBytes = 25 << 20
	// HeldMailMaxCount caps how many messages are held at once, and
	// HeldMailMaxTotalBytes what they take together, so held mail cannot fill the
	// disk or the backups.
	HeldMailMaxCount      = 200
	HeldMailMaxTotalBytes = 500 << 20
	// HeldMailDomainMaxCount and HeldMailDomainMaxBytes are what the senders of
	// one domain may take of that, save a listed sender's that passed the sender
	// check. A From can be made up, so a stranger using several domains can still
	// fill the rest.
	HeldMailDomainMaxCount = HeldMailMaxCount / 5
	HeldMailDomainMaxBytes = HeldMailMaxTotalBytes / 5
	// HeldMailTTL is how long a held message waits for an admin before it is
	// dropped.
	HeldMailTTL = 30 * 24 * time.Hour
	// MaxMailAttachments caps the attachments read of one message, and MaxMailParts
	// all its parts, with its text and the small pictures of its layout.
	MaxMailAttachments = 200
	MaxMailParts       = 5000
	// MaxMailFiles caps the files filed from one message at a time: as many as one
	// upload in the browser takes.
	MaxMailFiles = 50
	// MaxMailHeaderBytes caps the header of a message, and MaxPartHeaderBytes that
	// of one of its parts: a header is read whole, and an ordinary one takes a few KB.
	MaxMailHeaderBytes = 256 << 10
	MaxPartHeaderBytes = 64 << 10
	// MailNameBytes is how much is kept of an attachment's name: the longest most
	// file systems take.
	MailNameBytes = 255
	// MailLineBytes is how much is kept of a subject or a Message-ID: the longest
	// line a message may have (RFC 5322).
	MailLineBytes = 998
	// MailAddressBytes is the longest sender's address read: 64 bytes, the @ and
	// a domain of 255 (RFC 5321).
	MailAddressBytes = 320
	// InlineImageSkipBytes: inline mail images smaller than this are signatures
	// and logos, not documents.
	InlineImageSkipBytes = 20 << 10

	// TrashRetention is how long a trashed document is kept before it is
	// purged.
	TrashRetention = 30 * 24 * time.Hour
	// AttributeUndo is how long a deleted or merged attribute keeps its values,
	// so that the change can be undone: as long as a document stays in the Trash.
	AttributeUndo = TrashRetention
	// AttributeChangeRetention is how long a change to an attribute stays
	// listed in Activity. It is far past AttributeUndo, so nothing still to be
	// undone goes with it.
	AttributeChangeRetention = 365 * 24 * time.Hour
	// FormTrialsKept is how many answers about a form of attributes are kept:
	// far more than the forms one household has in use at once.
	FormTrialsKept = 100
	// AttributesOn caps the attributes on at once, which all go into every
	// filing request and every row of the screen.
	AttributesOn = 12
	// AttributeNameRunes and AttributeRuleRunes cap an attribute's name and
	// rule, which go into every filing request too.
	AttributeNameRunes = 40
	AttributeRuleRunes = 1000
	// UpgradeCopyRetention is how long the copy of the database made before an
	// upgrade is kept. It still holds what has since been deleted for good.
	UpgradeCopyRetention = 30 * 24 * time.Hour
	// SecurityLogRetention is how long security log entries are kept before
	// they are pruned, long enough to investigate a late-found incident.
	SecurityLogRetention = 365 * 24 * time.Hour
	// MailSeenRetention is how long the record of a handled message is kept
	// once the message has left the read folder.
	MailSeenRetention = 180 * 24 * time.Hour
	// SnapshotsKept is how many nightly database snapshots are kept.
	SnapshotsKept = 3
	// OrphanMinAge protects files that are still being ingested from the
	// orphan sweep.
	OrphanMinAge = 24 * time.Hour
	// PdfiumIdleClose is how long the PDF engine stays loaded without work;
	// closing it returns its memory when the archive is idle.
	PdfiumIdleClose = 60 * time.Second
	// PdfiumCallTime is how long one page may hold the PDF engine, which serves
	// one page at a time. The slowest scan measured, a colour A4 at 600 dpi in
	// JPEG 2000, takes 1.3 s on a fast machine; a small server gets ten times that.
	PdfiumCallTime = 15 * time.Second
	// PdfiumUnlockTime is how long the copy of a PDF without its password may
	// take, which is work on every page at once: 100 MB took 3 s on a fast machine.
	PdfiumUnlockTime = 60 * time.Second
	// PdfiumGoneTime is how much longer a page is worked on once nobody waits for
	// it: enough to finish an ordinary one, which is then kept.
	PdfiumGoneTime = 2 * time.Second
	// PhotoDecodeTime is how long one photo may hold the heavy slot. The slowest
	// measured, a 24 megapixel HEIC, takes 2 s on a fast machine: a small server
	// gets ten times that, and three times over for being busy.
	PhotoDecodeTime = 60 * time.Second
	// SlowRest is how long a page or photo that ran out of time is refused at
	// once: the machine may only have been busy, so it ends before a failed job's
	// first retry, 30 s on. SlowAgainRest is for one that is slow again within
	// that long.
	SlowRest      = 20 * time.Second
	SlowAgainRest = time.Hour
	// PdfiumSlowPages is how many slow pages rest their whole file.
	PdfiumSlowPages = 3

	// UploadLinkTTL is how long after a link for another app is made an upload
	// over it may begin, and PublicLinkTTL the same for a link made for one file,
	// which its holder sends at once.
	UploadLinkTTL = 15 * time.Minute
	PublicLinkTTL = 5 * time.Minute
	// MaxLiveUploadLinks caps the links one person has waiting at once.
	MaxLiveUploadLinks = 50
	// UploadLinkTries is how often one link may be tried: room to send the right
	// file after a refused one, but not without end.
	UploadLinkTries = 5
	// MCPBulkCap caps ids per bulk call from Claude, which acts faster than a
	// person can review.
	MCPBulkCap = 100
	// WebBulkCap caps ids per bulk call from the web app.
	WebBulkCap = 500
	// MCPReadChars is the default amount of document text returned per read,
	// to keep a model's context small.
	MCPReadChars = 20000

	// StepUpTTL is how long a step-up grant for a destructive action lasts.
	StepUpTTL = 120 * time.Second
	// PasskeyCeremonyTTL is how long a begun passkey ceremony waits for its
	// finish call.
	PasskeyCeremonyTTL = 5 * time.Minute
	// FreshSignIn is how recent a sign-in must be to add a first passkey.
	FreshSignIn = 5 * time.Minute
	// RecoverySessionTTL is the lifetime of a session made by the recovery
	// command, long enough to repair access and short enough to be safe.
	RecoverySessionTTL = time.Hour
	// SessionTTL is the sliding lifetime of a normal session.
	SessionTTL = 30 * 24 * time.Hour
	// LoginFailuresBeforeLock is the password failures that lock an account.
	LoginFailuresBeforeLock = 5
	// ArgonConcurrency caps password hashes running at once; each holds ~19 MiB.
	ArgonConcurrency = 2
	// LockDuration is how long a locked account refuses sign-in.
	LockDuration = 15 * time.Minute
	// OAuthAccessTTL is the lifetime of an access token for Claude.
	OAuthAccessTTL = time.Hour
	// OAuthRefreshIdle is how long an unused refresh token stays valid.
	OAuthRefreshIdle = 90 * 24 * time.Hour

	ClassifyHeadPages = 3
	ClassifyTailPages = 2
	// EmbedDims is the embedding size; 512 keeps vectors small with little loss.
	EmbedDims = 512
	// ChunkChars is the text length of one embedded chunk.
	ChunkChars = 2000
	// ChunkOverlap keeps a sentence cut at a chunk edge present in both chunks.
	ChunkOverlap = 256
)
