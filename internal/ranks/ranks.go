// Package ranks has the ranks that members get for their points.
package ranks

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
)

// All is the one list of ranks, from low to high. The number of a rank is its
// place in this list, from 1; the database stores only that number, so the order
// must never change. The rest can: the bot changes the roles at its next start.
var All = []Rank{
	{"Sapphire", 0, "01-Sapphire.png", 0x5580F5},
	{"Emerald", 10_000, "02-Emerald.png", 0x17E74E},
	{"Ruby", 30_000, "03-Ruby.png", 0xF84A2B},
	{"Diamond", 60_000, "04-Diamond.png", 0x9EE7FF},
	{"Dragonstone", 100_000, "05-Dragonstone.png", 0xD45FE8},
	{"Onyx", 200_000, "06-Onyx.png", 0x8C8C8C},
	{"Zenyte", 350_000, "07-Zenyte.png", 0xE47A1A},
	{"Hero", 600_000, "08-Hero.png", 0x9B6BFF},
	{"Legend", 1_000_000, "09-Legend.png", 0xC2CFA5},
	{"Myth", 2_000_000, "10-Myth.png", 0x1E9BEA},
}

// Rank is one line of the list.
type Rank struct {
	Name    string // also of the Discord role
	Points  int    // that a member needs
	Picture string // a square PNG file in the folder pictures
	Color   int    // of the role and of the cards about this rank
}

//go:embed pictures
var pictures embed.FS

// Pictures has the files of the list in its folder pictures.
var Pictures fs.FS = pictures

// Get returns the rank with a number.
func Get(number int) Rank { return All[number-1] }

// For returns the number of the highest rank that points are enough for. It is
// never lower than 1, also not for points below zero.
func For(points int) int {
	number := 1
	for number < len(All) && points >= All[number].Points {
		number++
	}
	return number
}

// PNG returns the content of the picture.
func (r Rank) PNG() ([]byte, error) { return fs.ReadFile(Pictures, "pictures/"+r.Picture) }

// PictureID identifies the content of the picture: another picture has another
// ID, also in a file with the same name.
func (r Rank) PictureID() (string, error) {
	png, err := r.PNG()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(png)
	return hex.EncodeToString(sum[:]), nil
}
