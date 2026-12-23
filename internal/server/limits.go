package server

// Every size and count limit in one place.
const (
	// BodyBytes is the largest item body; anything bigger goes up as a file.
	BodyBytes = 256 * 1024
	// Refs is the number of files one item can use.
	Refs = 2000
	// NameChars is the number of characters in an item's name.
	NameChars = 200
	// DeviceChars is the number of characters in a device name.
	DeviceChars = 80
	// OpsPerPush is the number of changes per push.
	OpsPerPush = 200
	// RefsPerPush is the number of files across all changes in one push.
	RefsPerPush = 20_000
	// PushBytes is the request size for push.
	PushBytes = 64 * 1024 * 1024
	// RequestBytes is the request size for everything else except file uploads.
	RequestBytes = 64 * 1024
	// ChangesDefault and ChangesMax are the changes per page.
	ChangesDefault = 500
	ChangesMax     = 1000
	// UploadPieceBytes is the largest piece of a resumable upload (PUT /v1/uploads).
	UploadPieceBytes = 16 * 1024 * 1024
	// UnfinishedUploadsPerUser is how many unfinished resumable uploads one user can keep;
	// starting another drops their oldest.
	UnfinishedUploadsPerUser = 5
	// UnfinishedUploadDays is how long an unfinished resumable upload is kept without a new piece.
	UnfinishedUploadDays = 7
	// UploadsPerUser is how many uploads one user can run at once.
	UploadsPerUser = 3
	// PasswordChecks is how many password checks the server runs at once (each takes ~19 MB
	// and a CPU core).
	PasswordChecks = 4
	EmailChars     = 320
	PasswordMin    = 10
	PasswordMax    = 200
	// NotesBytes is the size limit of release notes.
	NotesBytes = 32 * 1024
)
