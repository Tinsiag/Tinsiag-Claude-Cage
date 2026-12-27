/*
 * noVNC: HTML5 VNC client
 * Copyright (C) 2019 The noVNC authors
 * Licensed under MPL 2.0 (see LICENSE.txt)
 *
 * See README.md for usage and integration instructions.
 *
 */

export default class RawDecoder {
    constructor() {
        this._lines = 0;
    }

    decodeRect(x, y, width, height, sock, display, depth) {
        if ((width === 0) || (height === 0)) {
            return true;
        }

        if (this._lines === 0) {
            this._lines = height;
        }

        const pixelSize = depth == 8 ? 1 : 4;
        const bytesPerLine = width * pixelSize;

        // Paint complete rows already received together. Don't wait for
        // later rows or include bytes belonging to the next rectangle.
        const curY = y + (height - this._lines);
        const lines = Math.min(this._lines, Math.floor(sock.rQavailable() / bytesPerLine));
        if (!lines) { return false; }
        const pixels = width * lines;
        let data = sock.rQshiftBytes(bytesPerLine * lines, false);

        if (depth == 8) {
            const newdata = new Uint8Array(pixels * 4);
            for (let i = 0; i < pixels; i++) {
                newdata[i * 4 + 0] = ((data[i] >> 0) & 0x3) * 255 / 3;
                newdata[i * 4 + 1] = ((data[i] >> 2) & 0x3) * 255 / 3;
                newdata[i * 4 + 2] = ((data[i] >> 4) & 0x3) * 255 / 3;
                newdata[i * 4 + 3] = 255;
            }
            data = newdata;
        } else {
            for (let i = 3; i < data.length; i += 4) {
                data[i] = 255;
            }
        }

        display.blitImage(x, curY, width, lines, data, 0);
        this._lines -= lines;
        return this._lines === 0;
    }
}
