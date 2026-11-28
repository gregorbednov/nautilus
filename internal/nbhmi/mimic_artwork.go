package nbhmi

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	imagecolor "image/color"
	"image/draw"
	"image/png"
)

func mimicStateArtwork(off, on string) (map[int]string, error) {
	if off == "" && on == "" {
		return nil, nil
	}
	result := make(map[int]string, 2)
	for i, value := range []string{off, on} {
		rgb, err := panelColor(value)
		if err != nil || value == "" {
			return nil, fmt.Errorf("explicit toggle colors require both offColor and onColor in #RRGGBB")
		}
		box := image.Rect(0, 0, 8, 8)
		img := image.NewRGBA(box)
		color := imagecolor.RGBA{R: byte(rgb >> 16), G: byte(rgb >> 8), B: byte(rgb), A: 255}
		draw.Draw(img, box, image.NewUniform(color), image.Point{}, draw.Src)
		var data bytes.Buffer
		if err := png.Encode(&data, img); err != nil {
			return nil, err
		}
		result[i] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
	}
	return result, nil
}
