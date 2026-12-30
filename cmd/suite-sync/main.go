// Command suite-sync runs the server (`suite-sync serve`); the other commands manage it (see
// README.md).
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"suitesync/internal/server"
)

const usage = `Usage:
  suite-sync serve
  suite-sync health
  suite-sync user add <email> <name> [--admin] [--password-stdin]
  suite-sync user list
  suite-sync user reset <email> [--password-stdin]
  suite-sync user disable <email>
  suite-sync user enable <email>
  suite-sync backup
  suite-sync restore <backup .sqlite file>
  suite-sync release list [app]
  suite-sync release remove <app> <platform> <version>

On your own computer:
  suite-sync release keygen
  suite-sync release bundle <app> <version> <installer>... [--notes <file>] [--out <file>]
      signs the installers and packs them into one file; drop it on the server's
      admin page (https://<server>/admin) to publish it`

var flags = []string{"--admin", "--password-stdin"}

func main() {
	if ranAsService() || ranAfterInstall() {
		return
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	var pos []string
	var notes, out *string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--notes":
			if i+1 >= len(args) {
				return errors.New("--notes needs a file")
			}
			i++
			notes = &args[i]
		case a == "--out":
			if i+1 >= len(args) {
				return errors.New("--out needs a file name")
			}
			i++
			out = &args[i]
		case strings.HasPrefix(a, "--"):
			if !slices.Contains(flags, a) {
				return fmt.Errorf("unknown option %s\n\n%s", a, usage)
			}
		default:
			pos = append(pos, a)
		}
	}
	flag := func(f string) bool { return slices.Contains(args, f) }
	config, err := server.ConfigFromEnv()
	if err != nil {
		return err
	}
	at := func(i int) string { return pos[i] }
	is := func(want ...string) bool {
		if len(pos) != len(want) {
			return false
		}
		for i, w := range want {
			if w != "*" && pos[i] != w {
				return false
			}
		}
		return true
	}
	switch {
	case is("serve"):
		return serve(config, untilSignal)
	case is("health"):
		return health(config)
	case is("user", "add", "*", "*"):
		return withApp(config, func(a *server.App) error {
			pw, shown, err := password(flag("--password-stdin"))
			if err != nil {
				return err
			}
			hash, err := server.HashPassword(pw)
			if err != nil {
				return err
			}
			u, err := server.CLIAddUser(a, at(2), at(3), hash, flag("--admin"))
			if err != nil {
				return err
			}
			fmt.Printf("Added %s (%s).\n", u.Email, u.Name)
			if shown {
				fmt.Printf("Password: %s\n", pw)
			}
			return nil
		})
	case is("user", "list"):
		return withApp(config, func(a *server.App) error {
			users, err := server.CLIUsers(a)
			if err != nil {
				return err
			}
			for _, u := range users {
				admin, off := "", ""
				if u.Admin {
					admin = "  admin"
				}
				if u.Disabled {
					off = "  turned off"
				}
				fmt.Printf("%s  %s%s%s\n", u.Email, u.Name, admin, off)
			}
			return nil
		})
	case is("user", "reset", "*"):
		return withApp(config, func(a *server.App) error {
			u, err := server.CLIFind(a, at(2))
			if err != nil {
				return err
			}
			pw, shown, err := password(flag("--password-stdin"))
			if err != nil {
				return err
			}
			hash, err := server.HashPassword(pw)
			if err != nil {
				return err
			}
			if err := server.CLISetPassword(a, u.ID, hash); err != nil {
				return err
			}
			fmt.Printf("New password set for %s; all their devices are signed out.\n", u.Email)
			if shown {
				fmt.Printf("Password: %s\n", pw)
			}
			return nil
		})
	case is("user", "disable", "*") || is("user", "enable", "*"):
		return withApp(config, func(a *server.App) error {
			u, err := server.CLIFind(a, at(2))
			if err != nil {
				return err
			}
			off := at(1) == "disable"
			if err := server.CLISetDisabled(a, u.ID, off); err != nil {
				return err
			}
			state := "turned on"
			if off {
				state = "turned off and signed out everywhere"
			}
			fmt.Printf("%s is now %s.\n", u.Email, state)
			return nil
		})
	case is("backup"):
		return withApp(config, func(a *server.App) error {
			p, err := server.RunBackup(a)
			if err != nil {
				return err
			}
			fmt.Printf("Saved %s\n", p)
			if err := server.CLISecondCopy(a); err != nil {
				// The backup itself is made, so the command still succeeds.
				fmt.Fprintf(os.Stderr, "The Second Copy failed: %v\n", err)
			}
			return nil
		})
	case is("restore", "*"):
		missing, err := server.StageRestore(config, at(1))
		if err != nil {
			return err
		}
		if n := len(missing); n > 0 {
			files := "uploaded files"
			if n == 1 {
				files = "uploaded file"
			}
			fmt.Printf("%d %s couldn't be restored:\n- %s\nThe rest of the backup is restored without them.\n\n", n, files, strings.Join(missing, "\n- "))
		}
		fmt.Println("The backup will be put in place when the server next starts. Restart it now. App releases stay as they are at that moment.")
		return nil
	case len(pos) >= 2 && len(pos) <= 3 && pos[0] == "release" && pos[1] == "list":
		return withApp(config, func(a *server.App) error {
			var filter *server.Name
			if len(pos) == 3 {
				n, err := server.ParseName(pos[2])
				if err != nil {
					return err
				}
				filter = &n
			}
			list, err := server.CLIReleases(a, filter)
			if err != nil {
				return err
			}
			for _, r := range list {
				fmt.Printf("%s  %s  %s  %s  %.1f MB\n", r.App, r.Platform, r.Version, r.FileName, float64(r.Size)/1e6)
			}
			return nil
		})
	case is("release", "remove", "*", "*", "*"):
		return withApp(config, func(a *server.App) error {
			app, err := server.ParseName(at(2))
			if err != nil {
				return err
			}
			platform, err := server.ParseName(at(3))
			if err != nil {
				return err
			}
			version, err := server.ParseVersion(at(4))
			if err != nil {
				return err
			}
			removed, err := server.CLIRemoveRelease(a, app, platform, version)
			if err != nil {
				return err
			}
			if !removed {
				return fmt.Errorf("there's no %s %s for %s", app, version, platform)
			}
			fmt.Printf("Removed %s %s for %s.\n", app, version, platform)
			return nil
		})
	case is("release", "keygen"):
		path := server.DefaultKeyPath()
		public, err := server.Keygen(path)
		if err != nil {
			return err
		}
		fmt.Printf("Saved the signing key to %s\n", path)
		fmt.Print("Back it up somewhere safe. Without it you can't publish updates that installed apps accept.\n\n")
		fmt.Printf("Public key (build this into each app):\n%s\n", public)
		return nil
	case len(pos) >= 5 && pos[0] == "release" && pos[1] == "bundle":
		text := ""
		if notes != nil {
			b, err := os.ReadFile(*notes)
			if err != nil {
				return fmt.Errorf("can't read the notes file %s: %w", *notes, err)
			}
			if !utf8.Valid(b) {
				// Rust's read_to_string refuses it with these words.
				return fmt.Errorf("can't read the notes file %s: stream did not contain valid UTF-8", *notes)
			}
			text = string(b)
		}
		var builds []server.BundleFile
		for _, f := range pos[4:] {
			platform := server.GuessPlatform(f)
			if platform == "" {
				return fmt.Errorf("can't tell which computers %s is for; installers are .dmg (Mac) or .exe/.msi (Windows)", f)
			}
			n, err := server.ParseName(platform)
			if err != nil {
				return err
			}
			builds = append(builds, server.BundleFile{Platform: n, Path: f})
		}
		outPath := fmt.Sprintf("%s-%s-release.tar", pos[2], pos[3])
		if out != nil {
			outPath = *out
		}
		app, err := server.ParseName(pos[2])
		if err != nil {
			return err
		}
		version, err := server.ParseVersion(pos[3])
		if err != nil {
			return err
		}
		m, err := server.MakeBundle(server.DefaultKeyPath(), app, version, text, builds, outPath)
		if err != nil {
			return err
		}
		var parts []string
		for _, b := range m.Builds {
			parts = append(parts, fmt.Sprintf("%s (%s)", b.FileName, b.Platform))
		}
		fmt.Printf("Made %s with %s.\n", outPath, strings.Join(parts, ", "))
		fmt.Println("Drop it on the server's admin page (/admin) to publish it.")
		return nil
	}
	return errors.New(usage)
}

func withApp(config *server.Config, f func(a *server.App) error) error {
	a, err := server.OpenApp(config)
	if err != nil {
		return err
	}
	defer a.DB.Close()
	return f(a)
}

// password is read from stdin, or generated (true: show it).
func password(fromStdin bool) (string, bool, error) {
	if !fromStdin {
		return server.GeneratePassword(), true, nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", false, err
	}
	pw := strings.TrimRight(line, "\r\n")
	if err := server.CheckNewPassword(pw); err != nil {
		return "", false, err
	}
	return pw, false, nil
}

// health is for Docker's health check: is the server answering on its port?
func health(config *server.Config) error {
	port := config.Addr
	if i := strings.LastIndexByte(port, ':'); i >= 0 {
		port = port[i+1:]
	}
	conn, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		return fmt.Errorf("the server isn't answering: %w", err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	if _, err := conn.Write([]byte("GET /health HTTP/1.0\r\nHost: localhost\r\n\r\n")); err != nil {
		return err
	}
	b, _ := io.ReadAll(conn)
	if strings.Contains(string(b), `"ok":true`) {
		return nil
	}
	return errors.New("the server answered, but not with ok")
}

// untilSignal waits for Ctrl-C, or `docker stop` (SIGTERM).
func untilSignal() <-chan struct{} {
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	return ctx.Done()
}

// emailEndTime is how long stopping waits for an email that's being sent, so that it's saved as sent
// and doesn't go out again after the next start. Docker ends a server that takes 10 seconds to stop.
const emailEndTime = 5 * time.Second

// serve runs the server. It calls ready once people can use it, and stops when the channel ready
// gave is closed.
func serve(config *server.Config, ready func() (stop <-chan struct{})) error {
	a, err := server.StartApp(config)
	if err != nil {
		return err
	}
	stop := make(chan struct{})
	go server.Nightly(a, stop)
	go server.SecondCopies(a, stop)
	emails := make(chan struct{})
	go func() {
		defer close(emails)
		server.BackupEmails(a, stop)
	}()
	go server.MaintainTemplates(a, stop)
	go server.UpdateChecks(a, stop)
	ln, err := net.Listen("tcp", config.Addr)
	if err != nil {
		return fmt.Errorf("can't listen on %s; is something else using that port?: %w", config.Addr, err)
	}
	slog.Info(fmt.Sprintf("Church Show Sync %s listening on %s", server.VersionString, config.Addr))
	server.PruneSafetyCopies(a)
	if err := server.OfferSetup(a); err != nil {
		return err
	}
	srv := server.WebServer(a)
	if err := a.StartLocal(); err != nil {
		return err
	}
	var local sync.WaitGroup
	local.Go(func() { server.LocalConnections(a, stop) })
	asked := ready()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		close(stop)
		return err
	case <-asked:
	}
	close(stop)
	late := time.After(emailEndTime)
	a.Signals.Stop()
	_ = srv.Shutdown(context.Background())
	local.Wait()
	select {
	case <-emails:
	case <-late:
	}
	return a.DB.Close()
}
