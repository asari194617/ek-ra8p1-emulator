#include "frame_wire.h"

#include <stddef.h>

void ek_decimate_rgb565(uint8_t *output, const uint8_t *input)
{
    for (size_t y = 0; y < EK_FRAME_HEIGHT; ++y)
    {
        for (size_t x = 0; x < EK_FRAME_WIDTH; ++x)
        {
            /* Sample the center of each 4x4 block. VIN supplies RGB565LE. */
            size_t pixel = ((y * 4u + 2u) * EK_VIN_WIDTH + x * 4u + 2u) * 2u;
            *output++ = input[pixel];
            *output++ = input[pixel + 1u];
        }
    }
}

void ek_frame_header(uint8_t *header, const char *request_id, const uint8_t *pixels)
{
    uint32_t crc = UINT32_MAX;
    for (size_t i = 0; i < EK_FRAME_BYTES; ++i)
    {
        crc ^= pixels[i];
        for (uint8_t bit = 0; bit < 8u; ++bit)
        {
            crc = (crc >> 1) ^ ((crc & 1u) ? 0xedb88320u : 0u);
        }
    }

    header[0] = 'R';
    header[1] = 'A';
    header[2] = '8';
    header[3] = 'F';
    for (size_t i = 0; i < EK_REQUEST_ID_BYTES; ++i)
    {
        header[4u + i] = (uint8_t) request_id[i];
    }
    header[12] = (uint8_t) EK_FRAME_WIDTH;
    header[13] = (uint8_t) (EK_FRAME_WIDTH >> 8);
    header[14] = (uint8_t) EK_FRAME_HEIGHT;
    header[15] = (uint8_t) (EK_FRAME_HEIGHT >> 8);
    crc = ~crc;
    for (size_t i = 0; i < 4u; ++i)
    {
        header[16u + i] = (uint8_t) (crc >> (i * 8u));
    }
}
