package competition

// Logger provides minimal logging abstraction for package competition.
type Logger interface {
	Printf(format string, v ...any)
}
