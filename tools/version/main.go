// Command version is for the publishing workflow. Alone, it prints the server's version. With
// published versions after it, it prints true when the server's is newer than all the others.
package main

import (
	"fmt"
	"os"

	"suitesync/internal/server"
)

func main() {
	if len(os.Args) == 1 {
		fmt.Println(server.VersionString)
		return
	}
	newest := true
	for _, v := range os.Args[1:] {
		if _, err := server.ParseVersion(v); err != nil {
			continue // a release of something else
		}
		if v != server.VersionString && server.Newer(server.VersionString, v) <= 0 {
			newest = false
		}
	}
	fmt.Println(newest)
}
