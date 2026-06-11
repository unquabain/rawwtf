# RAWWTF

I recently got a Yashica + I'm Back Mimi digital camera from a Kickstarter that I backed a couple of years ago.
It has an option to save in "RAW" mode, but the generated file could not be opened by any software I could find.
Poking around in it, I found that it contained two channels of 3-byte data. Why only 2 channels? Everything I
know about color theory says that, no matter how you index the color space, you need three dimensions.

So I wrote this program to extract as much as I can from the "RAW" files. It makes a kind of retro-looking
2-color process PNG image.

## Usage

```
rawwtf [flags] <input.RAW>
```

**Flags:**

| Flag | Short | Default | Description |
|------|-------|---------|-------------|
| `--width` | `-w` | auto | Width of the image in pixels. If omitted, the program attempts to guess the width from the file size. |
| `--output` | `-o` | input filename | Output filename without extension. The output will be written as `<output>.png`. Defaults to the input filename's basename. |
| `--brighten` | `-b` | `5` | Brightness adjustment factor. Higher values brighten the image more aggressively using a non-linear (exponential) curve. |
| `--saturate` | `-s` | `0.6` | Saturation target. Controls how vivid the colors appear after normalization. |
| `--hue` | `-h` | `280` | Hue rotation in degrees applied after white-balancing. Shifts the overall color palette. |
| `--debug` | `-d` | off | Enables debug logging and writes intermediate PNG files at each processing stage (named `<output>_debug_01.png`, `_02.png`, etc.). |

**Example:**

```sh
# Basic conversion
rawwtf photo.RAW

# Specify width explicitly, boost saturation, write to output.png
rawwtf --width 2704 --saturate 0.9 --output output photo.RAW

# Debug mode — writes intermediate images at each processing stage
rawwtf --debug photo.RAW
```

## File Format

The `.RAW` files produced by the I'm Back Mimi are an undocumented proprietary format. Based on reverse engineering:

- The file is a flat binary stream with **no header**.
- Each pixel is encoded across **two consecutive rows** of raw data, each row being `width × 3` bytes wide.
- This gives **6 bytes per pixel** total: two groups of 3 bytes, referred to here as channel A and channel B.
- The bytes within each 3-byte group are **not in standard RGB order**; the program reads them as `[byte2, byte0, byte1]` to reconstruct a 24-bit value.
- Why only two channels instead of the usual three is unknown. The camera may capture a Bayer-like pattern that collapses to two meaningful channels, or it may be a quirk of the sensor or firmware.

If `--width` is not specified, the program guesses it by taking the square root of `fileSize / 6` (the number of pixels) and finding the nearest integer that divides the pixel count evenly.

## Image Processing Pipeline

The program converts the two-channel raw data to a color PNG through the following steps:

### 1. Channel-to-color mapping

For each pixel, the two 3-byte channel values are normalized to the range `[0, 1]`. The pixel's **lightness** is the average of the two channel values. The **difference** between them drives saturation and hue: a larger difference means more saturated color, and the sign of the difference selects one of two opposing hues (±90° in HSL space), producing the characteristic two-color-process look.

### 2. Brightness adjustment (Pass 1)

The image is converted to the **OkLab** perceptually uniform color space. Lightness values are passed through a non-linear exponential curve (`expm1`-based skew) controlled by `--brighten`. This lifts shadows without blowing out highlights. The per-pixel chroma vectors are also accumulated to compute the **image-wide average hue offset** for white-balancing in the next pass.

### 3. White balance + hue rotation (Pass 2)

The average chroma offset computed in Pass 1 is subtracted from every pixel, removing any overall color cast. The resulting chroma is then rotated by the `--hue` angle (in degrees), shifting the palette to the target hue. The maximum saturation across all pixels is tracked here for use in normalization.

### 4. Saturation normalization (Pass 3)

Each pixel's saturation is scaled so the most saturated pixel in the image reaches the `--saturate` target. A **parabolic lightness-aware adjustment** is applied: midtone pixels receive the full saturation boost, while very bright highlights and deep shadows receive progressively less, preventing oversaturation at the extremes.

### 5. PNG output

The processed image is encoded and written as a standard PNG file.

---

If `--debug` is enabled, intermediate PNG snapshots are saved after each pass so you can inspect how each step affects the image.
