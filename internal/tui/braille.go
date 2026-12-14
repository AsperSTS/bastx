package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// brailleBit maps (subX 0..1, subY 0..3) to its Unicode Braille dot bit.
var brailleBit = [4][2]rune{
	{0x01, 0x08},
	{0x02, 0x10},
	{0x04, 0x20},
	{0x40, 0x80},
}

// TimeWindowResult holds the exact sliced window and wall-clock bounds.
type TimeWindowResult struct {
	Values    []float64
	StartTime time.Time
	EndTime   time.Time
	ActualPan int
	MaxPan    int
}

// SliceTimeWindow extracts an exact `winSize`-sample window shifted back by `panOffset` samples.
func SliceTimeWindow(values []float64, times []time.Time, winSize, panOffset int) TimeWindowResult {
	n := len(values)
	if n == 0 || winSize <= 0 {
		return TimeWindowResult{}
	}
	maxPan := n - winSize
	if maxPan < 0 {
		maxPan = 0
	}
	if panOffset < 0 {
		panOffset = 0
	}
	if panOffset > maxPan {
		panOffset = maxPan
	}
	end := n - panOffset
	start := end - winSize
	if start < 0 {
		start = 0
	}
	res := TimeWindowResult{
		Values:    values[start:end],
		ActualPan: panOffset,
		MaxPan:    maxPan,
	}
	if len(times) == n && end > start {
		res.StartTime = times[start]
		res.EndTime = times[end-1]
	}
	return res
}

// ResampleBucketMax maps `window` onto `target` horizontal points, preserving every peak.
func ResampleBucketMax(window []float64, target int) []float64 {
	if target <= 0 || len(window) == 0 {
		return nil
	}
	if len(window) == 1 {
		out := make([]float64, target)
		for i := range out {
			out[i] = window[0]
		}
		return out
	}
	out := make([]float64, target)
	if len(window) <= target {
		// Linear interpolation across full width so small windows fill 100% smoothly.
		for i := 0; i < target; i++ {
			pos := float64(i) * float64(len(window)-1) / float64(target-1)
			lo := int(math.Floor(pos))
			hi := int(math.Ceil(pos))
			frac := pos - float64(lo)
			out[i] = window[lo]*(1-frac) + window[hi]*frac
		}
		return out
	}
	// Bucket-max downsampling so switching 1m -> 5m -> 10m never loses a single spike!
	for i := 0; i < target; i++ {
		lo := (i * len(window)) / target
		hi := ((i + 1) * len(window)) / target
		if hi <= lo {
			hi = lo + 1
		}
		if hi > len(window) {
			hi = len(window)
		}
		mx := window[lo]
		for j := lo + 1; j < hi; j++ {
			if window[j] > mx {
				mx = window[j]
			}
		}
		out[i] = mx
	}
	return out
}

// RenderBrailleChart draws a bold, full-width Unicode Braille chart for CPU or Network.
// When `rxSeries` and `txSeries` are provided (`netMode == true`), high spikes shift to amber/red
// while normal bars show download (green) vs upload (teal) dominance.
func RenderBrailleChart(window []float64, rxWindow, txWindow []float64, pctMode bool, width, height int, unit string) ([]string, float64) {
	if height < 3 {
		height = 3
	}
	const yAxisW = 6
	plotW := width - yAxisW - 1
	if plotW < 10 {
		plotW = 10
	}
	dotW := plotW * 2
	dotH := height * 4

	peak := 0.0
	for _, v := range window {
		if v > peak {
			peak = v
		}
	}
	yMax := math.Max(10.0, math.Ceil(peak*1.25))
	if pctMode && yMax > 100 {
		yMax = 100
	}

	pts := ResampleBucketMax(window, dotW)
	var rxPts, txPts []float64
	netMode := !pctMode && len(rxWindow) > 0 && len(txWindow) > 0
	if netMode {
		rxPts = ResampleBucketMax(rxWindow, plotW)
		txPts = ResampleBucketMax(txWindow, plotW)
	}

	grid := make([][]rune, height)
	colMax := make([]float64, plotW)
	for r := range grid {
		grid[r] = make([]rune, plotW)
	}

	setDot := func(x, y int) {
		if x < 0 || x >= dotW || y < 0 || y >= dotH {
			return
		}
		grid[y/4][x/2] |= brailleBit[y%4][x%2]
	}

	prevX, prevY := -1, -1
	for x, v := range pts {
		norm := v / yMax
		if norm < 0 {
			norm = 0
		}
		if norm > 1 {
			norm = 1
		}
		y := dotH - 1 - int(math.Round(norm*float64(dotH-1)))
		if v > colMax[x/2] {
			colMax[x/2] = v
		}
		for fy := y; fy < dotH; fy++ {
			setDot(x, fy)
		}
		setDot(x, y)
		if y > 0 {
			setDot(x, y-1)
		}
		if prevX >= 0 {
			drawBrailleLine(prevX, prevY, x, y, func(px, py int) {
				setDot(px, py)
				for fy := py; fy < dotH; fy++ {
					setDot(px, fy)
				}
			})
		}
		prevX, prevY = x, y
	}

	greenS := lipgloss.NewStyle().Foreground(colGreen)
	amberS := lipgloss.NewStyle().Foreground(colAmber)
	redS := lipgloss.NewStyle().Foreground(colRed)
	tealS := lipgloss.NewStyle().Foreground(colTeal)
	axisStyle := styleDim

	out := make([]string, 0, height)
	for r := 0; r < height; r++ {
		var yLbl string
		switch r {
		case 0:
			yLbl = fmt.Sprintf("%4.0f%s", yMax, unit)
		case height / 2:
			yLbl = fmt.Sprintf("%4.0f%s", yMax/2, unit)
		case height - 1:
			yLbl = fmt.Sprintf("%4.0f%s", 0.0, unit)
		default:
			yLbl = "     "
		}
		var row strings.Builder
		curCol := -1 // 0=green, 1=amber, 2=red, 3=teal
		var runBuf strings.Builder
		flushRun := func() {
			if runBuf.Len() == 0 {
				return
			}
			switch curCol {
			case 2:
				row.WriteString(redS.Render(runBuf.String()))
			case 1:
				row.WriteString(amberS.Render(runBuf.String()))
			case 3:
				row.WriteString(tealS.Render(runBuf.String()))
			default:
				row.WriteString(greenS.Render(runBuf.String()))
			}
			runBuf.Reset()
		}
		for c := 0; c < plotW; c++ {
			if grid[r][c] == 0 {
				flushRun()
				curCol = -1
				row.WriteByte(' ')
				continue
			}
			var colID int
			if pctMode {
				switch {
				case colMax[c] >= 85:
					colID = 2
				case colMax[c] >= 65:
					colID = 1
				default:
					colID = 0
				}
			} else {
				switch {
				case peak >= 40 && colMax[c] >= peak*0.88:
					colID = 2
				case peak >= 25 && colMax[c] >= peak*0.68:
					colID = 1
				case netMode && c < len(rxPts) && c < len(txPts) && txPts[c] > rxPts[c]:
					colID = 3
				default:
					colID = 0
				}
			}
			if colID != curCol {
				flushRun()
				curCol = colID
			}
			runBuf.WriteRune(0x2800 | grid[r][c])
		}
		flushRun()
		out = append(out, axisStyle.Render(PadLeft(yLbl, 5)+"│")+row.String())
	}
	return out, peak
}

// RenderSpectrumChart draws crisp, tightly packed vertical bars for RAM,
// auto-zoomed around [minVal..maxVal] with clean single semantic coloring (green/amber/red).
func RenderSpectrumChart(window []float64, width, height int) (lines []string, minV, maxV float64) {
	if height < 3 {
		height = 3
	}
	const yAxisW = 6
	plotW := width - yAxisW - 1
	if plotW < 10 {
		plotW = 10
	}
	numBars := plotW

	if len(window) == 0 {
		window = []float64{0}
	}
	minV, maxV = window[0], window[0]
	for _, v := range window[1:] {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}

	// Zoom Y-axis cleanly around actual RAM band (minimum 4% span) so micro-variations stand out.
	span := maxV - minV
	pad := math.Max(1.5, span*0.35)
	yLo := math.Floor(math.Max(0, minV-pad))
	yHi := math.Ceil(math.Min(100, maxV+pad))
	if yHi-yLo < 4 {
		yHi = math.Min(100, yLo+4)
	}

	bars := ResampleBucketMax(window, numBars)
	subBlocks := []rune{' ', '▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}
	totalLevels := height * 8

	greenS := lipgloss.NewStyle().Foreground(colGreen)
	amberS := lipgloss.NewStyle().Foreground(colAmber)
	redS := lipgloss.NewStyle().Foreground(colRed)

	out := make([]string, 0, height)
	for r := 0; r < height; r++ {
		var yLbl string
		switch r {
		case 0:
			yLbl = fmt.Sprintf("%4.0f%%", yHi)
		case height / 2:
			yLbl = fmt.Sprintf("%4.0f%%", (yHi+yLo)/2)
		case height - 1:
			yLbl = fmt.Sprintf("%4.0f%%", yLo)
		default:
			yLbl = "     "
		}

		rowFromBot := height - 1 - r
		rowLo := rowFromBot * 8
		rowHi := rowLo + 8

		var row strings.Builder
		curCol := -1
		var runBuf strings.Builder
		flushRun := func() {
			if runBuf.Len() == 0 {
				return
			}
			switch curCol {
			case 2:
				row.WriteString(redS.Render(runBuf.String()))
			case 1:
				row.WriteString(amberS.Render(runBuf.String()))
			default:
				row.WriteString(greenS.Render(runBuf.String()))
			}
			runBuf.Reset()
		}
		for _, v := range bars {
			norm := (v - yLo) / (yHi - yLo)
			if norm < 0 {
				norm = 0
			}
			if norm > 1 {
				norm = 1
			}
			lvl := int(math.Round(norm * float64(totalLevels)))
			if lvl < 1 {
				lvl = 1
			}
			var ch rune
			switch {
			case lvl >= rowHi:
				ch = '█'
			case lvl <= rowLo:
				ch = ' '
			default:
				ch = subBlocks[lvl-rowLo]
			}
			if ch == ' ' {
				flushRun()
				curCol = -1
				row.WriteByte(' ')
				continue
			}
			colID := 0
			if v >= 85 {
				colID = 2
			} else if v >= 65 {
				colID = 1
			}
			if colID != curCol {
				flushRun()
				curCol = colID
			}
			runBuf.WriteRune(ch)
		}
		flushRun()
		out = append(out, styleDim.Render(PadLeft(yLbl, 5)+"│")+row.String())
	}
	return out, minV, maxV
}

func drawBrailleLine(x0, y0, x1, y1 int, plot func(int, int)) {
	dx := absInt(x1 - x0)
	dy := -absInt(y1 - y0)
	sx := -1
	if x0 < x1 {
		sx = 1
	}
	sy := -1
	if y0 < y1 {
		sy = 1
	}
	err := dx + dy
	for {
		plot(x0, y0)
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// RenderScrollbar returns a vertical scrollbar column of height `h`.
func RenderScrollbar(total, visible, scrollFromBottom, h int) []string {
	bar := make([]string, h)
	if h <= 0 {
		return bar
	}
	if total <= visible || visible <= 0 {
		for i := range bar {
			bar[i] = styleDim.Render("│")
		}
		return bar
	}
	thumbH := int(math.Round(float64(visible) / float64(total) * float64(h)))
	if thumbH < 1 {
		thumbH = 1
	}
	if thumbH > h {
		thumbH = h
	}
	maxScroll := total - visible
	if scrollFromBottom > maxScroll {
		scrollFromBottom = maxScroll
	}
	if scrollFromBottom < 0 {
		scrollFromBottom = 0
	}
	posRatio := 1.0 - float64(scrollFromBottom)/float64(maxScroll)
	thumbStart := int(math.Round(posRatio * float64(h-thumbH)))
	for i := 0; i < h; i++ {
		if i >= thumbStart && i < thumbStart+thumbH {
			bar[i] = styleTeal.Render("┃")
		} else {
			bar[i] = styleDim.Render("│")
		}
	}
	return bar
}

// WrapText wraps a plain string cleanly on word boundaries to fit maxWidth without horizontal overflow.
func WrapText(s string, maxWidth int) []string {
	if maxWidth <= 4 {
		return []string{Truncate(s, maxWidth)}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	var cur strings.Builder
	curLen := 0
	for _, w := range words {
		wLen := len([]rune(w))
		if wLen > maxWidth {
			if curLen > 0 {
				lines = append(lines, cur.String())
				cur.Reset()
				curLen = 0
			}
			r := []rune(w)
			for len(r) > maxWidth {
				lines = append(lines, string(r[:maxWidth]))
				r = r[maxWidth:]
			}
			cur.WriteString(string(r))
			curLen = len(r)
			continue
		}
		if curLen == 0 {
			cur.WriteString(w)
			curLen = wLen
		} else if curLen+1+wLen <= maxWidth {
			cur.WriteByte(' ')
			cur.WriteString(w)
			curLen += 1 + wLen
		} else {
			lines = append(lines, cur.String())
			cur.Reset()
			cur.WriteString(w)
			curLen = wLen
		}
	}
	if curLen > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}
