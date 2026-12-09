package app

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const taskbarLyricRowPadding = 1

type taskbarLyricStyle struct {
	original, translation string
	font                  string
	size, height          float32
}

type taskbarLyricLayout struct {
	width, height float32
	paint         func(*ui.Painter, float32, float32, s.Color)
}

func (l *taskbarLyricLayout) Size() (float32, float32) { return l.width, l.height }

type taskbarLyricRows struct {
	original, translation *taskbarLyricLayout
}

type taskbarLyricPresentation struct {
	frame statusLyricsFrame
	dark  bool
}

func taskbarLyricsView(presentation func() taskbarLyricPresentation, position func() time.Duration) {
	c := ui.Current()
	c.Root().Style(s.Background(s.Transparent))
	size := c.Size()
	lyrics := ui.NewMemo(func() taskbarLyricStyle {
		frame := presentation().frame
		original, translation := frame.original, frame.translation
		if original == "" {
			original, translation = translation, ""
		}
		font := frame.font
		if font == "" {
			font = c.Theme().Font
		}
		return taskbarLyricStyle{original, translation, font, float32(frame.fontSize), size.Get().Height}
	})
	rows := ui.NewMemo(func() taskbarLyricRows { return shapeTaskbarLyricRows(lyrics.Get()) })
	color := func() s.Color {
		if presentation().dark {
			return s.RGB(245, 245, 247)
		}
		return s.RGB(33, 33, 36)
	}
	const padding, gap = 2, 7
	cover := ui.NewMemo(func() *ui.Bitmap {
		if art := presentation().frame.cover; art != nil {
			return art.bitmap
		}
		return nil
	})
	coverSize := ui.NewMemo(func() float32 {
		if cover.Get() != nil {
			return min(32, max(1, size.Get().Height-4))
		}
		return 0
	})
	available := ui.NewMemo(func() float32 {
		width := size.Get().Width - 2*padding
		if side := coverSize.Get(); side > 0 {
			width -= side + gap
		}
		return max(0, width)
	})
	progress := ui.NewSignal(float32(0))
	type motion struct {
		timing            statusLyricsTiming
		position          time.Duration
		playing, overflow bool
	}
	ui.Watch(func() motion {
		frame, r, width := presentation().frame, rows.Get(), available.Get()
		return motion{frame.timing, frame.position, frame.playing, width > 0 &&
			(r.original != nil && r.original.width > width || r.translation != nil && r.translation.width > width)}
	}, func(track, _ motion) {
		var tick func()
		var cancel func()
		tick = func() {
			at := track.position
			if track.playing && position != nil {
				at = position()
			}
			value, wake := taskbarLyricsMotion(track.timing, at)
			progress.Set(value)
			if track.playing && track.overflow && wake > 0 {
				cancel = c.After(wake, tick)
			}
		}
		tick()
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
	})
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, padding, 0, padding), s.Gap(gap), s.Align(s.Center)).Children(func() {
		ui.Show(func() bool { return cover.Get() != nil }, func() {
			side := func() s.Length { return s.Length(coverSize.Get()) }
			ui.Image(func() ui.ImageSource { return cover.Get() }).Fit(ui.Cover).Style(s.Width(side), s.Height(side), s.NoShrink(true), s.Radius(5))
		})
		ui.Show(func() bool { return rows.Get().original != nil && available.Get() > 0 }, func() {
			ui.Column().Style(s.Width(func() s.Length { return s.Length(available.Get()) }), s.NoShrink(true)).Children(func() {
				drawTaskbarLyricRow(func() *taskbarLyricLayout { return rows.Get().original },
					func() string { return lyrics.Get().original }, color, progress.Get)
				ui.Show(func() bool { return rows.Get().translation != nil }, func() {
					drawTaskbarLyricRow(func() *taskbarLyricLayout { return rows.Get().translation },
						func() string { return lyrics.Get().translation }, func() s.Color { return color().Alpha(0.78) }, progress.Get)
				})
			})
		})
	})
}

func shapeTaskbarLyricRows(style taskbarLyricStyle) taskbarLyricRows {
	if style.original == "" {
		return taskbarLyricRows{}
	}
	budget := style.height - 2*taskbarLyricRowPadding
	secondary := max(8, style.size-3)
	if style.translation != "" {
		budget -= 2 * taskbarLyricRowPadding
	}
	for size := style.size; size >= 1 && budget > 0; {
		original := shapeTaskbarLyricLine(style.original, style.font, size, 600)
		total := original.height
		var translation *taskbarLyricLayout
		if style.translation != "" {
			translation = shapeTaskbarLyricLine(style.translation, style.font, secondary, 400)
			total += translation.height
		}
		if total <= budget {
			return taskbarLyricRows{original, translation}
		}
		scale := min(0.95, budget/total)
		size, secondary = size*scale, secondary*scale
	}
	return taskbarLyricRows{}
}

func shapeTaskbarLyricLine(line, font string, size float32, weight int) *taskbarLyricLayout {
	layout := ui.ShapeText(line, s.Of(s.Font(font), s.FontSize(size), s.FontWeight(weight)), 0)
	w, h := layout.Width, layout.Height
	return &taskbarLyricLayout{width: w, height: h, paint: func(p *ui.Painter, x, y float32, color s.Color) {
		p.Text(layout, x, y, color)
	}}
}

func drawTaskbarLyricRow(layout func() *taskbarLyricLayout, label func() string, color func() s.Color, progress func() float32) {
	type drawState struct {
		layout   *taskbarLyricLayout
		color    s.Color
		progress float32
	}
	var current drawState
	el := ui.Box().Style(s.Width(s.Fill), s.Height(func() s.Length {
		if row := layout(); row != nil {
			return s.Length(row.height + 2*taskbarLyricRowPadding)
		}
		return 0
	})).Label(label).Draw(func(p *ui.Painter, r ui.Rect) {
		row := current.layout
		if row == nil {
			return
		}
		offset := max(0, (r.W-row.width)/2) - max(0, row.width-r.W)*current.progress
		p.Clip(r, 0, func() {
			row.paint(p, r.X+offset, r.Y+taskbarLyricRowPadding, current.color)
		})
	})
	ui.Watch(func() drawState { return drawState{layout(), color(), progress()} }, func(v, _ drawState) {
		current = v
		el.Repaint()
	})
}

func taskbarLyricsMotion(timing statusLyricsTiming, position time.Duration) (float32, time.Duration) {
	if timing.end <= timing.start {
		return 0, 0
	}
	hold := min(350*time.Millisecond, (timing.end-timing.start)/8)
	start, end := timing.start+hold, timing.end-hold
	if position < start {
		return 0, start - position
	}
	if position >= end {
		return 1, 0
	}
	progress := float32(position-start) / float32(end-start)
	return progress, min(time.Second/30, end-position)
}
