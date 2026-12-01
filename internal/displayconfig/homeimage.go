package displayconfig

// The HOME artwork consists of row-major, little-endian RGB565 pixels.
const (
	HomeImageSide       = 64
	HomeImageSize       = HomeImageSide * HomeImageSide * 2
	HomeImageFilename   = "home-image.rgb565"
	HomeImageCapability = "home-image-rgb565-v1"
)
