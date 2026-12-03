package audit

import (
	"context"
)

type entryKey struct{}

func WithEntry(ctx context.Context, entry *LogEntry) context.Context {
	return context.WithValue(ctx, entryKey{}, entry)
}

func EntryFromContext(ctx context.Context) *LogEntry {
	entry, _ := ctx.Value(entryKey{}).(*LogEntry)
	return entry
}
