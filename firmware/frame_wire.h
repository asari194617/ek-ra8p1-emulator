#ifndef EK_RA8P1_FRAME_WIRE_H
#define EK_RA8P1_FRAME_WIRE_H

#include <stdint.h>

#define EK_VIN_WIDTH 1024u
#define EK_VIN_HEIGHT 600u
#define EK_FRAME_WIDTH (EK_VIN_WIDTH / 4u)
#define EK_FRAME_HEIGHT (EK_VIN_HEIGHT / 4u)
#define EK_FRAME_BYTES (EK_FRAME_WIDTH * EK_FRAME_HEIGHT * 2u)
#define EK_HEADER_BYTES 20u
#define EK_REQUEST_ID_BYTES 8u

void ek_decimate_rgb565(uint8_t *output, const uint8_t *input);
void ek_frame_header(uint8_t *header, const char *request_id, const uint8_t *pixels);

#endif
