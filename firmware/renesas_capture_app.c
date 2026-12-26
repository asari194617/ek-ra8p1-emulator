/*
 * EK-RA8P1 camera transfer app for the Renesas MIPI CSI example.
 * Camera bring-up follows the Renesas FSP sample (BSD-3-Clause).
 */
#include <stdbool.h>
#include <stdio.h>

#include "console/uart_console.h"
#include "frame_wire.h"
#include "mipi_csi_ep.h"
#include "mipi_csi_example_app.h"

static volatile bool requested;
static volatile bool ready;
static uint8_t frame[EK_FRAME_BYTES];

/* Called by the sample's VIN frame-complete callback, before the buffer is reused. */
void ek_camera_on_frame(const uint8_t *pixels)
{
    if (requested && pixels != NULL)
    {
        ek_decimate_rgb565(frame, pixels);
        __DMB();
        requested = false;
        ready = true;
    }
}

static bool valid_request(const char *request, uint32_t length)
{
    if (length != 1u + EK_REQUEST_ID_BYTES || request[0] != 'F')
    {
        return false;
    }
    for (uint32_t i = 1u; i < length; ++i)
    {
        char digit = request[i];
        if (!((digit >= '0' && digit <= '9') || (digit >= 'a' && digit <= 'f')))
        {
            return false;
        }
    }
    return true;
}

static void write_bytes(const uint8_t *data, size_t length)
{
    /* The upstream TX ring drops excess bytes. Drain short chunks before
     * queuing more so one frame never overruns the ring. */
    for (size_t i = 0; i < length; ++i)
    {
        uart_console_write_byte(data[i]);
        if ((i + 1u) % 512u == 0u)
        {
            uart_console_flush();
        }
    }
    uart_console_flush();
}

void mipi_csi_example_app_run(void)
{
    if (uart_console_init() != FSP_SUCCESS)
    {
        return;
    }
    if (i2c_control_init() != FSP_SUCCESS ||
        set_switch_state(MIPI_SEL_PIN, HIGH_STATE) != FSP_SUCCESS ||
        camera_open() != FSP_SUCCESS ||
        vin_camera_start(&g_vin_cfg) != FSP_SUCCESS)
    {
        printf("EK-RA8P1 camera initialization failed\r\n");
        uart_console_flush();
        return;
    }

    while (true)
    {
        if (!uart_console_has_line())
        {
            R_BSP_SoftwareDelay(1u, BSP_DELAY_UNITS_MILLISECONDS);
            continue;
        }
        char input[UART_CONSOLE_RX_BUFFER_SIZE];
        uint32_t length = uart_console_read(input, sizeof(input));
        if (!valid_request(input, length))
        {
            continue;
        }

        ready = false;
        requested = true;
        for (uint32_t waited = 0; !ready && waited < 1000u; ++waited)
        {
            R_BSP_SoftwareDelay(1u, BSP_DELAY_UNITS_MILLISECONDS);
        }
        requested = false;
        if (!ready)
        {
            continue;
        }

        __DMB();
        uint8_t header[EK_HEADER_BYTES];
        ek_frame_header(header, &input[1], frame);
        write_bytes(header, sizeof(header));
        write_bytes(frame, sizeof(frame));
    }
}
