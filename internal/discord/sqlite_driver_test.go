package discord

// The board tests open real SQLite databases, so they register the driver
// that package main registers in production.
import _ "modernc.org/sqlite"
