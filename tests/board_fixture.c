/* Emit a firmware frame to exercise the Pi reader without target hardware. */
#include <stdio.h>
#include <string.h>

#include "frame_wire.h"

static uint8_t input[EK_VIN_WIDTH * EK_VIN_HEIGHT * 2u];
static uint8_t frame[EK_FRAME_BYTES];

int main(int argc, char **argv)
{
    if (argc != 2 || strlen(argv[1]) != EK_REQUEST_ID_BYTES)
    {
        return 1;
    }
    for (size_t y = 0; y < EK_VIN_HEIGHT; ++y)
    {
        for (size_t x = 0; x < EK_VIN_WIDTH; ++x)
        {
            uint16_t color = 0x4bad; /* Blue-gray roof. */
            if (y < 215u && x < 410u)
            {
                color = 0xffff; /* Snow. */
            }
            if (y > 410u && x > 670u)
            {
                color = 0x0000; /* Occlusion. */
            }
            if (x < 16u)
            {
                color = 0xf800; /* Known red RGB565LE calibration strip. */
            }
            size_t pixel = (y * EK_VIN_WIDTH + x) * 2u;
            input[pixel] = (uint8_t) color;
            input[pixel + 1u] = (uint8_t) (color >> 8);
        }
    }
    uint8_t header[EK_HEADER_BYTES];
    ek_decimate_rgb565(frame, input);
    ek_frame_header(header, argv[1], frame);
    return fwrite(header, 1, sizeof(header), stdout) == sizeof(header) &&
        fwrite(frame, 1, sizeof(frame), stdout) == sizeof(frame) ? 0 : 2;
}
