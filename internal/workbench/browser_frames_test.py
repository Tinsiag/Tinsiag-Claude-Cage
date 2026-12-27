import ctypes as c
import io
import random
import sys
import unittest
import zlib
from pathlib import Path
from struct import pack, unpack
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).parent))
from browser_frames import Screen, forward_controls, forward_inputs, frames, handshake, rectangles, updates


class FrameTest(unittest.TestCase):
    def test_small_damage_and_slow_viewer_keep_all_unsent_changes(self):
        # Fake an X server whose damage bounds only cover draws since the last
        # subtraction. A dropped capture must not make its rows disappear.
        screen = Screen.__new__(Screen)
        width, height = screen.size = 1, 8
        screen.previous = None
        storage = c.create_string_buffer(height * 8)
        screen.buffers = [(c.c_ubyte * (height * 4)).from_buffer(storage, i * height * 4) for i in range(2)]
        screen.address = c.addressof(storage)
        screen.extension = {}
        screen.damage, screen.region, screen.segment = 1, 2, 3
        screen.root = Mock()
        screen.root.get_geometry.return_value = Mock(width=width, height=height)
        screen.display = Mock()
        screen.display.pending_events.return_value = True
        screen.display.next_event.side_effect = lambda: setattr(screen.display.pending_events, 'return_value', False)
        pixels = bytearray(height * 4)
        rows = iter([0, 2, 5, 7, 1])
        sizes = []

        def draw(*args, **kwargs):
            row = next(rows)
            pixels[row * 4] = row + 10
            screen.bounds.return_value = Mock(y=row, height=1)

        def capture(y, height, offset, **kwargs):
            sizes.append(height)
            storage[offset:offset+height*4] = pixels[y*4:(y+height)*4]
            screen.display.pending_events.return_value = True
            return Mock(depth=24, size=height * 4)

        screen.bounds = Mock()
        screen.read = capture
        screen.display.damage_subtract.side_effect = draw
        requests = Mock()
        requests.recv.side_effect = [b'\0', b'\1', b'\1', b'']
        sent = []
        canvas = bytearray(len(pixels))

        def encode(current, plan, width, compressor):
            for y, n, dy, x1, x2 in plan:
                self.assertEqual(dy, 0)
                canvas[y*4:(y+n)*4] = current[y*4:(y+n)*4]
            return [bytes(canvas)]

        # Initial full frame, a speculative capture overtaken by a second
        # draw, then a small update with a request already waiting.
        ready = [([], [], [])] * 3 + [([requests], [], []), ([], [], [])]
        with patch.dict(sys.modules, {'Xlib.error': Mock(BadMatch=ValueError)}), \
             patch('browser_frames.select.select', side_effect=ready), \
             patch('browser_frames.time.monotonic', side_effect=[0, .050, .060]), \
             patch('browser_frames.rectangles', encode):
            frames(screen, requests, sent.append)
        self.assertEqual([list(packet[-32::4]) for packet in sent],
                         [[10, 0, 0, 0, 0, 0, 0, 0],
                          [10, 0, 12, 0, 0, 15, 0, 0],
                          [10, 0, 12, 0, 0, 15, 0, 17]])
        self.assertEqual(sizes[3], 1)

    def test_rejection_closes_before_any_screen_data(self):
        version = b'RFB 003.008\n'
        challenge = b'x' * 16
        rejected = pack('!II', 1, 6) + b'denied'
        server = io.BytesIO(version + b'\x01\x02' + challenge + rejected + b'private')
        client = io.BytesIO(version + b'\x02' + b'y' * 16)
        sent, received = io.BytesIO(), io.BytesIO()
        self.assertFalse(handshake(server, client, sent.write, received.write))
        self.assertEqual(received.getvalue(), version + b'\x01\x02' + challenge + rejected)
        self.assertEqual(server.read(), b'private')

    def test_client_clipboard_and_key_after_encoding_negotiation(self):
        encodings = pack('!BBHii', 2, 0, 2, 7, -239)
        clipboard = pack('!B3xi', 6, -4) + b'data'
        key = pack('!BBHI', 4, 1, 0, ord('a'))
        client = io.BytesIO(encodings + clipboard + key)
        output = io.BytesIO()
        with self.assertRaises(EOFError):
            forward_inputs(client, output.write, None)
        self.assertEqual(output.getvalue(), pack('!BBHii', 2, 0, 2, 0, -239) + clipboard + key)

    def test_cursor_and_clipboard_survive_pixel_replacement(self):
        pixel = pack('!HHHHi', 0, 0, 1, 1, 0) + bytes(4)
        cursor = pack('!HHHHi', 0, 0, 1, 1, -239) + b'\xff' * 5
        clipboard = pack('!B3xi', 3, -4) + bytes(4)
        server = io.BytesIO(pack('!HH', 0, 2) + pixel + cursor + clipboard)
        output = io.BytesIO()
        with self.assertRaises(EOFError):
            forward_controls(server, output.write)
        self.assertEqual(output.getvalue(), pack('!HH', 0, 1) + cursor + clipboard)

    def assert_reconstruction(self, previous, current, stride, plan):
        canvas = bytearray(previous)
        for y, n, dy, left, right in plan:
            source = bytes(canvas) if dy else current.raw
            for i in range(y * stride, (y + n) * stride, stride):
                j = i + dy * stride
                canvas[i+left:i+right] = source[j+left:j+right]
        self.assertTrue(canvas == current.raw)

    def test_scrolling_reconstructs_pixels_without_resending_page(self):
        width, height = 384, 480
        rng = random.Random(7)
        page = [rng.randbytes(width * 4) for _ in range(810)]
        # Fixed toolbar, stationary panel in the middle and a changing footer.
        def view(y):
            content = page[:40] + page[60+y:210+y] + page[210:250] + page[260+y:489+y] + [page[700+y]]
            return b''.join(page[i][:left] + row[left:right] + page[i][right:]
                            for i, row in enumerate(content))

        stride = width * 4
        for start, end, left, right in [(30, 41, 0, stride), (41, 30, 96, 1088), (0, 100, 0, 960)]:
            with self.subTest(start=start, end=end):
                prev, current = (c.create_string_buffer(view(i), stride * height) for i in (start, end))
                plan = list(updates(current, prev, stride, height))
                self.assert_reconstruction(prev, current, stride, plan)
                copied = 0
                for _, rows, shift, x1, x2 in plan:
                    if shift:
                        self.assertEqual((x1, x2), (left, right))
                        copied += rows
                self.assertGreater(copied, 360 - 2 * abs(end - start))
        self.assertEqual(list(updates(current, current, stride, height)), [])

    def test_floating_panel_does_not_force_a_full_page_repaint(self):
        stride, height = 1024 * 4, 480
        rng = random.Random(3)
        page = [rng.randbytes(stride) for _ in range(height + 16)]
        def view(offset):
            rows = page[offset:offset + height]
            for y in range(60, 120):
                rows[y] = bytes([offset]) * 320 + rows[y][320:-40] + bytes([y]) * 40
            return c.create_string_buffer(b''.join(rows), stride * height)
        for start, end in [(0, 16), (16, 0)]:
            previous, current = view(start), view(end)
            plan = list(updates(current, previous, stride, height))
            self.assert_reconstruction(previous, current, stride, plan)
            copied = sum(n * (right - left) for _, n, dy, left, right in plan if dy)
            self.assertGreater(copied, len(previous) * .9)

    def test_small_text_change_does_not_resend_the_whole_line(self):
        width, rows = 2240, 24
        before = c.create_string_buffer(width * rows * 4)
        after = c.create_string_buffer(len(before))
        for y in range(rows):
            start = (width * y + width - 4) * 4
            after[start:start+4] = bytes((y, 20, 30, 0))
        plan = list(updates(after, before, width * 4, rows))
        self.assert_reconstruction(before, after, width * 4, plan)
        self.assertLess(sum(n * (right - left) for _, n, _, left, right in plan), len(before) // 10)
        try:
            from PIL import Image
        except ImportError:
            self.skipTest("Decoding desktop rectangles requires Debian's Pillow dependency")
        packet, = rectangles(after, plan, width, zlib.compressobj(1))
        x, y, w, h, code, size = unpack('!HHHHiI', packet[:16])
        self.assertEqual((y, h, code, size), (0, rows, 6, len(packet) - 16))
        pixels = Image.frombytes('RGBA', (w, h), zlib.decompressobj().decompress(packet[16:]))
        for row in range(rows):
            self.assertEqual(pixels.getpixel((width - 4 - x, row)), (30, 20, row, 255))

    def test_one_changed_pixel_is_preserved(self):
        a = c.create_string_buffer(1024)
        b = c.create_string_buffer(1024)
        b[511] = b"X"
        self.assertEqual(list(updates(b, a, 32, 32)), [(15, 1, 0, 28, 32)])


if __name__ == '__main__':
    unittest.main()
