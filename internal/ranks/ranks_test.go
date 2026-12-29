package ranks

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"math/rand/v2"
	"strings"
	"testing"
	"testing/fstest"
)

// What Discord asks of a role and its icon.
const (
	maxNameLength   = 100
	minPictureSide  = 64
	maxPictureBytes = 256 * 1000
)

// problems returns what is wrong with a list of ranks and its pictures.
func problems(list []Rank, pictures fs.FS) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if len(list) != 10 {
		add("%d ranks, want 10", len(list))
	}
	names := map[string]bool{}
	for i, rank := range list {
		if length := len([]rune(rank.Name)); length == 0 || length > maxNameLength || names[rank.Name] {
			add("rank %d: the name %q is empty, too long or used twice", i+1, rank.Name)
		}
		names[rank.Name] = true
		if i == 0 && rank.Points != 0 {
			add("%s: needs %d points, want 0 for the first rank", rank.Name, rank.Points)
		}
		if i > 0 && rank.Points <= list[i-1].Points {
			add("%s: needs %d points, want more than %s", rank.Name, rank.Points, list[i-1].Name)
		}
		if rank.Color <= 0 || rank.Color > 0xFFFFFF { // Discord reads 0 as "no color"
			add("%s: the color #%06X is not one of #000001 to #FFFFFF", rank.Name, rank.Color)
		}
		data, err := fs.ReadFile(pictures, "pictures/"+rank.Picture)
		if err != nil {
			add("%s: no picture: %v", rank.Name, err)
			continue
		}
		if len(data) > maxPictureBytes {
			add("%s: the picture is too big: %d bytes", rank.Name, len(data))
		}
		picture, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			add("%s: the picture is not a PNG: %v", rank.Name, err)
			continue
		}
		size := picture.Bounds().Size()
		if size.X != size.Y {
			add("%s: the picture is not square: %v", rank.Name, size)
		}
		if min(size.X, size.Y) < minPictureSide {
			add("%s: the picture is too small: %v", rank.Name, size)
		}
	}
	return out
}

func TestTheListFitsDiscord(t *testing.T) {
	for _, problem := range problems(All, Pictures) {
		t.Error(problem)
	}
}

func picture(t *testing.T, width, height int, noise bool) *fstest.MapFile {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	if noise { // does not compress
		for i := range img.Pix {
			img.Pix[i] = byte(rand.Uint32())
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return &fstest.MapFile{Data: data.Bytes()}
}

// testList is a right list that does not follow the real one.
func testList() []Rank {
	var list []Rank
	for i := range 10 {
		list = append(list, Rank{Name: fmt.Sprintf("Rank%d", i+1), Points: 100 * i, Picture: fmt.Sprintf("%d.png", i+1), Color: i + 1})
	}
	return list
}

func TestAWrongListIsNoticed(t *testing.T) {
	const third = "pictures/3.png"
	for _, tt := range []struct {
		name  string
		wrong func(list []Rank, files fstest.MapFS)
		want  string
	}{
		{"right", func([]Rank, fstest.MapFS) {}, ""},
		{"missing", func(_ []Rank, files fstest.MapFS) { delete(files, third) }, "Rank3: no picture"},
		{"too big", func(_ []Rank, files fstest.MapFS) { files[third] = picture(t, 300, 300, true) }, "Rank3: the picture is too big"},
		{"too small", func(_ []Rank, files fstest.MapFS) { files[third] = picture(t, 63, 63, false) }, "Rank3: the picture is too small"},
		{"not square", func(_ []Rank, files fstest.MapFS) { files[third] = picture(t, 104, 103, false) }, "Rank3: the picture is not square"},
		{"not a PNG", func(_ []Rank, files fstest.MapFS) { files[third] = &fstest.MapFile{Data: []byte("GIF89a")} }, "Rank3: the picture is not a PNG"},
		{"same points", func(list []Rank, _ fstest.MapFS) { list[2].Points = list[1].Points }, "Rank3: needs 100 points, want more than Rank2"},
		{"not from 0", func(list []Rank, _ fstest.MapFS) { list[0].Points = 1 }, "Rank1: needs 1 points, want 0"},
		{"no color", func(list []Rank, _ fstest.MapFS) { list[2].Color = 0 }, "Rank3: the color #000000"},
		{"no name", func(list []Rank, _ fstest.MapFS) { list[2].Name = "" }, "rank 3: the name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			list, files := testList(), fstest.MapFS{}
			for _, rank := range list {
				files["pictures/"+rank.Picture] = picture(t, 104, 104, false)
			}
			tt.wrong(list, files)
			got := problems(list, files)
			if tt.want == "" && len(got) > 0 || tt.want != "" && (len(got) != 1 || !strings.HasPrefix(got[0], tt.want)) {
				t.Errorf("problems = %q, want %q", got, tt.want)
			}
		})
	}
	short, files := testList()[:9], fstest.MapFS{}
	for _, rank := range short {
		files["pictures/"+rank.Picture] = picture(t, 104, 104, false)
	}
	if got := problems(short, files); len(got) != 1 {
		t.Errorf("problems with nine ranks = %q, want one", got)
	}
}

func TestFor(t *testing.T) {
	defer func(real []Rank) { All = real }(All)
	All = testList()
	for i, rank := range All {
		if got := For(rank.Points); got != i+1 {
			t.Errorf("For(%d) = %d, want %d (%s)", rank.Points, got, i+1, rank.Name)
		}
		if got := For(rank.Points - 1); got != max(i, 1) {
			t.Errorf("For(%d) = %d, want %d", rank.Points-1, got, max(i, 1))
		}
	}
	if got := For(1 << 40); got != 10 {
		t.Errorf("For(very much) = %d, want 10", got)
	}
}
