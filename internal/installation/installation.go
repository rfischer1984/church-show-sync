// Package installation is where an installed server's things are. The server uses it, and so does
// the program that the Start menu opens, which has nothing else of the server in it.
package installation

const (
	// SetupCodeFile is in the data folder while the server has no accounts. It has only the Setup
	// Code.
	SetupCodeFile = "setup-code.txt"
	// LogFolder is in the data folder, and LogFile is the log's newest part.
	LogFolder = "logs"
	LogFile   = "server.log"
)
