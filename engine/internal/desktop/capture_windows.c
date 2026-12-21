//go:build no_gstreamer

#include <windows.h>
#include <stdint.h>
#include <stdlib.h>
#include <opus/opus.h>
#include <vpx/vp8cx.h>
#include <vpx/vpx_encoder.h>

// The main screen, fitted into width x height, encoded as VP8 the way Chrome
// does for mirroring: no delay, no reordering, and tolerant of loss.
typedef struct TCScreen {
    HDC screen, target;
    HBITMAP bitmap;
    HGDIOBJ previous;
    BYTE *bgra;
    vpx_image_t *image;
    vpx_codec_ctx_t codec;
    vpx_codec_enc_cfg_t config;
    int ready, width, height;
} TCScreen;

void tc_screen_close(TCScreen *s) {
    if (!s) return;
    if (s->ready) vpx_codec_destroy(&s->codec);
    if (s->image) vpx_img_free(s->image);
    if (s->previous) SelectObject(s->target, s->previous);
    if (s->bitmap) DeleteObject(s->bitmap);
    if (s->target) DeleteDC(s->target);
    if (s->screen) ReleaseDC(NULL, s->screen);
    free(s);
}

TCScreen *tc_screen_open(int width, int height, int fps, int kbps, int threads) {
    TCScreen *s = calloc(1, sizeof(*s));
    if (!s) return NULL;
    s->width = width;
    s->height = height;
    s->screen = GetDC(NULL);
    s->target = CreateCompatibleDC(s->screen);
    BITMAPINFO info = {0};
    info.bmiHeader.biSize = sizeof(info.bmiHeader);
    info.bmiHeader.biWidth = width;
    info.bmiHeader.biHeight = -height;
    info.bmiHeader.biPlanes = 1;
    info.bmiHeader.biBitCount = 32;
    s->bitmap = CreateDIBSection(s->screen, &info, DIB_RGB_COLORS, (void **)&s->bgra, NULL, 0);
    s->image = vpx_img_alloc(NULL, VPX_IMG_FMT_I420, width, height, 16);
    if (!s->screen || !s->target || !s->bitmap || !s->image) goto fail;
    s->previous = SelectObject(s->target, s->bitmap);
    SetStretchBltMode(s->target, HALFTONE);
    SetBrushOrgEx(s->target, 0, 0, NULL);

    if (vpx_codec_enc_config_default(vpx_codec_vp8_cx(), &s->config, 0)) goto fail;
    s->config.g_w = width;
    s->config.g_h = height;
    s->config.g_timebase.num = 1;
    s->config.g_timebase.den = 90000;
    s->config.g_threads = threads;
    s->config.g_lag_in_frames = 0;
    s->config.g_error_resilient = VPX_ERROR_RESILIENT_DEFAULT;
    s->config.rc_end_usage = VPX_CBR;
    s->config.rc_target_bitrate = kbps;
    s->config.rc_min_quantizer = 4;
    s->config.rc_max_quantizer = 56;
    s->config.rc_undershoot_pct = 100;
    s->config.rc_overshoot_pct = 15;
    s->config.rc_buf_initial_sz = 500;
    s->config.rc_buf_optimal_sz = 600;
    s->config.rc_buf_sz = 1000;
    s->config.rc_dropframe_thresh = 0;
    s->config.kf_mode = VPX_KF_AUTO;
    s->config.kf_max_dist = 3 * fps;
    if (vpx_codec_enc_init(&s->codec, vpx_codec_vp8_cx(), &s->config, 0)) goto fail;
    s->ready = 1;
    vpx_codec_control(&s->codec, VP8E_SET_CPUUSED, -8);
    vpx_codec_control(&s->codec, VP8E_SET_STATIC_THRESHOLD, 1);
    vpx_codec_control(&s->codec, VP8E_SET_SCREEN_CONTENT_MODE, 1);
    return s;
fail:
    tc_screen_close(s);
    return NULL;
}

int tc_screen_bitrate(TCScreen *s, int kbps) {
    s->config.rc_target_bitrate = kbps;
    return vpx_codec_enc_config_set(&s->codec, &s->config);
}

static int tc_screen_draw(TCScreen *s) {
    int sw = GetSystemMetrics(SM_CXSCREEN), sh = GetSystemMetrics(SM_CYSCREEN);
    if (sw <= 0 || sh <= 0) return 0;
    int w = s->width, h = s->height;
    if ((int64_t)w * sh > (int64_t)h * sw) w = h * sw / sh;
    else h = w * sh / sw;
    int x = (s->width - w) / 2, y = (s->height - h) / 2;
    if (x || y) PatBlt(s->target, 0, 0, s->width, s->height, BLACKNESS);
    if (!StretchBlt(s->target, x, y, w, h, s->screen, 0, 0, sw, sh, SRCCOPY)) return 0;
    CURSORINFO cursor = {.cbSize = sizeof(cursor)};
    if (GetCursorInfo(&cursor) && (cursor.flags & CURSOR_SHOWING)) {
        ICONINFO icon;
        if (GetIconInfo(cursor.hCursor, &icon)) {
            DrawIconEx(s->target, x + cursor.ptScreenPos.x * w / sw - (int)icon.xHotspot,
                y + cursor.ptScreenPos.y * h / sh - (int)icon.yHotspot, cursor.hCursor, 0, 0, 0, NULL, DI_NORMAL);
            if (icon.hbmMask) DeleteObject(icon.hbmMask);
            if (icon.hbmColor) DeleteObject(icon.hbmColor);
        }
    }
    GdiFlush();
    return 1;
}

static void tc_convert(TCScreen *s) {
    int w = s->width, h = s->height;
    for (int row = 0; row < h; row++) {
        const BYTE *p = s->bgra + (size_t)row * w * 4;
        BYTE *luma = s->image->planes[0] + (size_t)row * s->image->stride[0];
        for (int i = 0; i < w; i++, p += 4) luma[i] = 16 + ((66 * p[2] + 129 * p[1] + 25 * p[0] + 128) >> 8);
    }
    for (int row = 0; row < h / 2; row++) {
        const BYTE *a = s->bgra + (size_t)row * 2 * w * 4, *b = a + w * 4;
        BYTE *u = s->image->planes[1] + (size_t)row * s->image->stride[1];
        BYTE *v = s->image->planes[2] + (size_t)row * s->image->stride[2];
        for (int i = 0; i < w / 2; i++, a += 8, b += 8) {
            int blue = a[0] + a[4] + b[0] + b[4], green = a[1] + a[5] + b[1] + b[5], red = a[2] + a[6] + b[2] + b[6];
            u[i] = 128 + ((-38 * red - 74 * green + 112 * blue + 512) >> 10);
            v[i] = 128 + ((112 * red - 94 * green - 18 * blue + 512) >> 10);
        }
    }
}

// Captures and encodes one frame. Returns its size, 0 for none, negative for an error.
int tc_screen_frame(TCScreen *s, int64_t pts, int64_t duration, int force_key, const void **data, int *key) {
    if (!tc_screen_draw(s)) return 0; // the lock screen or a UAC prompt is up
    tc_convert(s);
    if (vpx_codec_encode(&s->codec, s->image, pts, (unsigned long)duration, force_key ? VPX_EFLAG_FORCE_KF : 0, VPX_DL_REALTIME)) return -1;
    vpx_codec_iter_t iter = NULL;
    const vpx_codec_cx_pkt_t *packet;
    while ((packet = vpx_codec_get_cx_data(&s->codec, &iter))) {
        if (packet->kind != VPX_CODEC_CX_FRAME_PKT) continue;
        *data = packet->data.frame.buf;
        *key = (packet->data.frame.flags & VPX_FRAME_IS_KEY) != 0;
        return (int)packet->data.frame.sz;
    }
    return 0;
}

OpusEncoder *tc_opus_open(int bitrate) {
    int error = 0;
    OpusEncoder *encoder = opus_encoder_create(48000, 2, OPUS_APPLICATION_AUDIO, &error);
    if (error) return NULL;
    opus_encoder_ctl(encoder, OPUS_SET_BITRATE(bitrate));
    return encoder;
}
