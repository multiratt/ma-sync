package gfx

import "image/color"

func TileAccentColor(key string) color.RGBA {
	switch key {
	case "nowplaying":
		return color.RGBA{88, 196, 221, 255}
	case "offline":
		return color.RGBA{46, 160, 102, 255}
	case "tracks":
		return color.RGBA{72, 180, 238, 255}
	case "playlists":
		return color.RGBA{168, 118, 255, 255}
	case "albums":
		return color.RGBA{227, 165, 58, 255}
	case "artists":
		return color.RGBA{235, 112, 148, 255}
	case "favorites":
		return color.RGBA{218, 79, 73, 255}
	case "recent":
		return color.RGBA{92, 184, 152, 255}
	case "search":
		return color.RGBA{88, 166, 255, 255}
	case "players":
		return color.RGBA{120, 210, 196, 255}
	case "sd":
		return color.RGBA{210, 140, 88, 255}
	case "radio":
		return color.RGBA{242, 153, 74, 255}
	case "podcasts":
		return color.RGBA{187, 107, 217, 255}
	default:
		return color.RGBA{142, 155, 174, 255}
	}
}

// DrawMusicIcon renders clean vector-style tile icons on the software canvas.
func DrawMusicIcon(c *Canvas, key string, x, y, size int) {
	col := TileAccentColor(key)
	bg := color.RGBA{22, 27, 36, 255}
	c.FillRoundRect(x, y, size, size, size/4, bg)
	c.StrokeRect(x, y, size, size, 1, col)

	cx := x + size/2
	cy := y + size/2
	u := max(2, size/10)

	switch key {
	case "nowplaying":
		// Equalizer bars
		heights := []int{3, 6, 4, 7, 3}
		bw := max(3, u)
		gap := max(2, u/2)
		totalW := len(heights)*bw + (len(heights)-1)*gap
		sx := cx - totalW/2
		baseY := y + size - u*2
		for i, h := range heights {
			bh := h * u
			c.FillRoundRect(sx+i*(bw+gap), baseY-bh, bw, bh, bw/2, col)
		}
	case "offline":
		// Download arrow + base line
		c.FillRect(cx-u/2, cy-u*3, u, u*4, col)
		for i := 0; i < u*2; i++ {
			c.FillRect(cx-u*2+i, cy+i/2, u*4-i*2, 1, col)
		}
		c.FillRect(cx-u*3, cy+u*2+u/2, u*6, max(2, u/2), col)
	case "tracks":
		// Beamed eighth note
		c.FillCircle(cx-u*2, cy+u*2, u+u/3, col)
		c.FillCircle(cx+u*2, cy+u, u+u/3, col)
		c.FillRect(cx-u, cy-u*2, max(2, u), u*4, col)
		c.FillRect(cx+u*3-u/2, cy-u*3, max(2, u), u*4, col)
		c.FillRect(cx-u, cy-u*3, u*4+u/2, max(3, u), col)
	case "playlists":
		for i := 0; i < 3; i++ {
			ry := cy - u*2 + i*u*2
			c.FillRect(cx-u*3, ry, u*6, max(2, u-1), col)
		}
	case "albums":
		c.FillCircle(cx, cy, u*3+u/2, col)
		c.FillCircle(cx, cy, u, bg)
	case "artists":
		c.FillCircle(cx, cy-u, u+u/2, col)
		c.FillRoundRect(cx-u*2-u/2, cy+u/2, u*5, u*2+u/2, u, col)
	case "favorites":
		c.FillCircle(cx-u, cy-u/2, u+u/3, col)
		c.FillCircle(cx+u, cy-u/2, u+u/3, col)
		for i := 0; i <= u*2+u/2; i++ {
			w := max(1, (u*2+u/2-i)*2)
			c.FillRect(cx-w/2, cy+i-u/4, w, 1, col)
		}
	case "recent":
		c.FillCircle(cx, cy, u*3, col)
		c.FillCircle(cx, cy, u*2+u/3, bg)
		c.FillRect(cx-1, cy-u*2, 3, u*2, col)
		c.FillRect(cx-1, cy, u*2-1, 3, col)
	case "search":
		c.FillCircle(cx-u/2, cy-u/2, u*2, col)
		c.FillCircle(cx-u/2, cy-u/2, u+u/4, bg)
		for i := 0; i < u*2; i++ {
			c.FillRect(cx+u+i/2, cy+u+i/2, max(2, u/2), max(2, u/2), col)
		}
	case "players":
		c.FillRoundRect(cx-u*2-u/2, cy-u*3, u*5, u*6, u/2, col)
		c.FillCircle(cx, cy+u, u+u/2, bg)
		c.FillCircle(cx, cy+u, u/2, col)
		c.FillCircle(cx, cy-u-u/2, u/2+1, bg)
	case "sd":
		c.FillRoundRect(cx-u*2, cy-u*3, u*4, u*6, u/2, col)
		c.FillRect(cx-u, cy-u*2, u/2, u, bg)
		c.FillRect(cx, cy-u*2, u/2, u, bg)
		c.FillRect(cx+u, cy-u*2, u/2, u, bg)
	case "radio":
		// Antenna + radio body
		c.FillRoundRect(cx-u*3, cy-u, u*6, u*4, u/2, col)
		c.FillCircle(cx-u, cy+u, u, bg)
		c.FillRect(cx+u, cy, u, u/2, bg)
		c.FillRect(cx+u, cy+u, u, u/2, bg)
		c.FillRect(cx-1, cy-u*3, 2, u*2, col)
		c.FillCircle(cx, cy-u*3, max(2, u/2), col)
	case "podcasts":
		// Microphone capsule + stand
		c.FillRoundRect(cx-u, cy-u*3, u*2, u*4, u, col)
		c.FillRect(cx-u*2, cy, max(2, u/2), u+u/2, col)
		c.FillRect(cx+u+u/2, cy, max(2, u/2), u+u/2, col)
		c.FillRect(cx-u*2, cy+u+u/2, u*4, max(2, u/2), col)
		c.FillRect(cx-1, cy+u*2, 2, u, col)
		c.FillRect(cx-u*2, cy+u*3, u*4, max(2, u/2), col)
	default: // settings
		c.FillCircle(cx, cy, u*2+u/2, col)
		c.FillCircle(cx, cy, u, bg)
	}
}
