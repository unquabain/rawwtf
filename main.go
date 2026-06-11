package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"iter"
	"math"
	"math/cmplx"
	"os"
	"path"
	"strings"

	"github.com/apex/log"
	"github.com/apex/log/handlers/cli"
	"github.com/lucasb-eyer/go-colorful"
	"github.com/spf13/pflag"
)

type ChannelPoint struct {
	a []byte
	b []byte
}

type Pixel struct {
	color.Color
	x, y int
}

type pixelSeq iter.Seq[Pixel]

func imageIterator(img image.Image) pixelSeq {
	var (
		bounds     = img.Bounds()
		minx, miny = bounds.Min.X, bounds.Min.Y
		maxx, maxy = bounds.Max.X, bounds.Max.Y
		x, y       int
	)
	return func(f func(Pixel) bool) {
		for x = minx; x < maxx; x++ {
			for y = miny; y < maxy; y++ {
				c := img.At(x, y)
				if !f(Pixel{c, x, y}) {
					return
				}
			}
		}
	}
}

type colorMapper func(color.Color) (color.Color, error)

func adjustImage(img image.Image, mapper colorMapper) error {
	for pixel := range imageIterator(img) {
		newColor, err := mapper(pixel.Color)
		if err != nil {
			return fmt.Errorf("error mapping color at %d, %d: %w", pixel.x, pixel.y, err)
		}
		img.(interface {
			Set(x, y int, c color.Color)
		}).Set(pixel.x, pixel.y, newColor)
	}
	return nil
}

func makeColor(cp *ChannelPoint) color.Color {
	// I don't know why there are only two channels. Here we do our best to make a two-color
	// separation.

	c1 := float64(uint32(cp.a[2])<<16|uint32(cp.a[0])<<8|uint32(cp.a[1])) / (1 << 24)
	c2 := float64(uint32(cp.b[2])<<16|uint32(cp.b[0])<<8|uint32(cp.b[1])) / (1 << 24)

	// The value (brightness) is the average of the two channels.
	val := (c1 + c2) / 2

	// The saturation and hue are determined by the difference between the two channels.
	a := (c2 - val) * 2
	sat := math.Abs(a)
	hue := math.Copysign(90.0, a)

	/*
		log.WithFields(log.Fields{
			"sat": sat,
			"hue": hue,
			"val": val,
		}).Debug("Calculated color components")
	*/
	return colorful.Hsl(hue, sat, val).Clamped()
}
func (rw *RawWTF) balanceImage(img image.Image) (image.Image, error) {
	rw.debug_write(img, "Original image")
	var (
		hueShift     = cmplx.Exp(complex(0, rw.Hue*math.Pi/180))
		offset       complex128
		maxSat       float64
		brightAdjust = makeSkew(rw.Brighten)
		numPixels    = img.Bounds().Dx() * img.Bounds().Dy()
		cNumPixels   = complex(float64(numPixels), 0)
	)
	// The idea is to get information about the whole image in order to make adjustments overall.
	// Unfortunately, we need to do this in several passes.

	// First pass to calculate the average hue and adjust brightness
	err := adjustImage(img, func(clr color.Color) (color.Color, error) {
		c, ok := colorful.MakeColor(clr)
		if !ok {
			return nil, fmt.Errorf("invalid color")
		}

		// Get a perceptually uniform representation of the color to calculate the average hue and adjust brightness
		l, a, b := c.OkLab()
		chroma := complex(a, b) / cNumPixels

		// Accumulate the average hue offset in order to remove any overall tint
		offset += chroma
		l = brightAdjust(l)
		return colorful.OkLab(l, a, b).Clamped(), nil

	})
	if err != nil {
		return nil, fmt.Errorf("error calculating average hue: %w", err)
	}
	rw.debug_write(img, "After adjusting brightness")
	if rw.DebugMode {
		r, theta := cmplx.Polar(offset)
		rw.WithFields(log.Fields{
			"offset":           offset,
			"offset amount":    r,
			"offset direction": theta * 180 / math.Pi,
		}).Debug("Calculated average hue offset")
	}

	// Remove the average hue and apply the hue shift; also calculate the maximum saturation for normalization
	// We need to do this in a separate pass because we need to calculate the maximum saturation after removing the average hue in order to normalize the saturation properly.
	err = adjustImage(img, func(c color.Color) (color.Color, error) {
		cf, ok := colorful.MakeColor(c)
		if !ok {
			return nil, fmt.Errorf("invalid color")
		}
		l, a, b := cf.OkLab()
		chroma := complex(a, b) - offset
		chroma *= hueShift
		if sat := cmplx.Abs(chroma); sat > maxSat {
			maxSat = sat
		}
		return colorful.OkLab(l, real(chroma), imag(chroma)).Clamped(), nil
	})
	if err != nil {
		return nil, fmt.Errorf("error normalizing image hue: %w", err)
	}
	rw.debug_write(img, "After hue and brightness adjustment")

	// Third pass to apply saturation adjustment
	sat := rw.Saturate / maxSat

	// This little function applies a parabolic shift to the saturation
	// based on the lightness in order to preserve some saturation in the
	// midtones while preventing oversaturation in the highlights and
	// shadows.
	satShift := func(x float64) float64 {
		return -4*sat*(x-0.5)*(x-0.5) + sat
	}
	rw.WithFields(log.Fields{
		"maxSat":   maxSat,
		"satShift": satShift,
	}).Debug("Calculated maximum saturation for normalization")
	err = adjustImage(img, func(c color.Color) (color.Color, error) {
		cf, ok := colorful.MakeColor(c)
		if !ok {
			return nil, fmt.Errorf("invalid color")
		}
		l, sat, h := cf.OkLch()
		sat *= satShift(l)
		return colorful.OkLch(l, sat, h).Clamped(), nil
	})
	rw.debug_write(img, "After saturation adjustment")
	return img, nil
}

// This function creates a skew function that can be used to adjust the brightness of the image in a non-linear way. The factor determines how much the brightness is adjusted, with higher values resulting in a more pronounced adjustment.
func makeSkew(factor float64) func(float64) float64 {
	factor *= -1
	expm1Factor := math.Expm1(factor)
	return func(l float64) float64 {
		return math.Expm1(l*factor) / expm1Factor
	}
}

// This function attempts to guess the dimensions of the image based on the file size. It assumes that the image is stored in a raw format with 6 bytes per pixel (2 channels of 3 bytes each). It starts with a guess for the width based on the square root of the file size and then adjusts it until it finds a width that divides the file size evenly.
func guessImageDimensions(fileSize int64) (int64, error) {
	s := float64(fileSize)
	r := math.Sqrt(s)
	guess := int64(math.Floor(r))
	for fileSize%guess != 0 {
		guess++
		if guess > fileSize {
			return 0, fmt.Errorf("unable to guess image dimensions for file size: %d", fileSize)
		}
	}
	return guess, nil
}

type RawWTF struct {
	Height    int64
	Width     int64
	Outfile   string
	Brighten  float64
	Saturate  float64
	Hue       float64
	DebugMode bool
	Infile    string
	log.Interface
	debug_write_counter int
}

func (r *RawWTF) debug_write(img image.Image, msg string, args ...any) error {
	if !r.DebugMode {
		return nil
	}

	r.debug_write_counter++
	filename := fmt.Sprintf("%s_debug_%02d.png", r.Outfile, r.debug_write_counter)
	r.WithFields(log.Fields{
		"filename": filename,
		"message":  fmt.Sprintf(msg, args...),
	}).Debug("Writing debug image")
	file, err := os.Create(filename)
	if err != nil {
		return fmt.Errorf("error creating debug output file: %w\n", err)
	}
	defer file.Close()
	err = png.Encode(file, img)
	if err != nil {
		return fmt.Errorf("error encoding debug PNG: %w\n", err)
	}
	return nil
}

func NewRawWTF() (*RawWTF, error) {
	rawwtf := &RawWTF{}
	pflag.Int64VarP(&rawwtf.Width, "width", "w", 0, "Width of the image")
	pflag.StringVarP(&rawwtf.Outfile, "output", "o", "", "Output filename (without extension)")
	pflag.Float64VarP(&rawwtf.Brighten, "brighten", "b", 5.0, "Brighten factor")
	pflag.Float64VarP(&rawwtf.Saturate, "saturate", "s", 0.6, "Saturate factor")
	pflag.Float64VarP(&rawwtf.Hue, "hue", "h", 280.0, "Hue shift factor")
	pflag.BoolVarP(&rawwtf.DebugMode, "debug", "d", false, "Enable debug logging")
	pflag.Parse()
	if pflag.NArg() < 1 {
		return nil, fmt.Errorf("no input file specified")
	}
	rawwtf.Infile = pflag.Arg(0)
	return rawwtf, nil
}

func (r *RawWTF) Init() error {
	if r.DebugMode {
		log.SetLevel(log.DebugLevel)
		r.Interface = log.WithField("debug", true)
		r.Debug("Debug logging enabled")
	} else {
		r.Interface = log.Log
	}

	stat, err := os.Stat(r.Infile)
	if err != nil {
		return fmt.Errorf("error accessing file: %w", err)
	}
	if stat.IsDir() {
		return fmt.Errorf("input path is a directory, expected a file: %s", r.Infile)
	}
	if r.Outfile == "" {
		ext := path.Ext(r.Infile)
		basename := strings.TrimSuffix(path.Base(r.Infile), ext)
		r.Outfile = basename
	}
	if r.Width <= 0 {
		dimGuess, err := guessImageDimensions(stat.Size() / 6)
		if err != nil {
			return fmt.Errorf("error guessing image dimensions: %w", err)
		}
		r.Width = dimGuess
	}

	r.Height = (stat.Size() / (r.Width * 2) / 3)
	r.WithFields(log.Fields{
		"file":   r.Infile,
		"size":   stat.Size(),
		"width":  r.Width,
		"height": r.Height,
	}).Info("Calculated image dimensions")
	return nil
}

func (r *RawWTF) readImage() (image.Image, error) {
	img := image.NewNRGBA(image.Rect(0, 0, int(r.Width), int(r.Height)))
	file, err := os.Open(r.Infile)
	if err != nil {
		r.WithError(err).Fatalf("Error opening file: %s", r.Infile)
	}
	defer file.Close()
	row := make([]ChannelPoint, r.Width)
	// The file is structured as interleaved rows of two sets of channels, so we read two rows at a time and combine them into the final image
	// I don't exactly know why there are only two channels.
	for y := 0; y < int(r.Height)*2; y++ {
		for x := 0; x < int(r.Width); x++ {
			buf := make([]byte, 3)
			_, err := file.Read(buf)
			if err != nil {
				r.WithError(err).Fatalf("Error reading file: %s at pos %d, %d (%d)", r.Infile, x, y/2, y%2)
			}
			if y%2 == 0 {
				row[x].a = buf
			} else {
				row[x].b = buf
			}
		}
		if y%2 == 1 {
			for x := 0; x < int(r.Width); x++ {
				img.Set(x, y/2, makeColor(&row[x]))
			}
		}
	}
	return img, nil
}

func (r *RawWTF) writeImage(img image.Image) error {
	file, err := os.Create(r.Outfile + ".png")
	if err != nil {
		return fmt.Errorf("error creating output file: %w\n", err)
	}
	defer file.Close()
	err = png.Encode(file, img)
	if err != nil {
		return fmt.Errorf("error encoding PNG to %s.png: %w\n", r.Outfile, err)
	}
	return nil
}

func (r *RawWTF) Run() error {
	img, err := r.readImage()
	if err != nil {
		r.WithError(err).Fatalf("Error reading image")
	}
	balancedImg, err := r.balanceImage(img)
	if err != nil {
		r.WithError(err).Fatalf("Error balancing image")
	}

	err = r.writeImage(balancedImg)
	if err != nil {
		r.WithError(err).Fatalf("Error writing image")
	}

	r.Infof("Images created successfully: %s.png\n", r.Outfile)
	return nil

}

func main() {
	log.SetHandler(cli.New(os.Stderr))
	rawwtf, err := NewRawWTF()
	if err != nil {
		log.WithError(err).Fatal("Error parsing command-line arguments")
	}
	if err := rawwtf.Init(); err != nil {
		log.WithError(err).Fatal("Initialization error")
	}
	if err := rawwtf.Run(); err != nil {
		log.WithError(err).Fatal("Error processing image")
	}
}
