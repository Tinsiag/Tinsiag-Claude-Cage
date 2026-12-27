"""Local viewer for a 24-bit Xvnc desktop. Only the pixel source changes.

The viewer still authenticates with Xvnc and uses its cursor, clipboard and
input handling. A frame request is a credit, never a queue of old snapshots.
"""
import ctypes as c
import io
import os
import select
import socket
import sys
import threading
import time
import zlib
from collections import Counter
from struct import pack, unpack

# Avoid dropping and reacquiring the GIL for every short row comparison.
memcmp = c.PyDLL('msvcrt' if os.name == 'nt' else None).memcmp
memcmp.argtypes = (c.c_void_p, c.c_void_p, c.c_size_t)


def equal_edge(a, b, start, end, *, suffix=False):
    """Boundary of matching pixels from one edge of a row interval."""
    lo, hi = 0, (end - start) // 4
    while lo < hi:
        pixels = (lo + hi + 1) // 2
        offset = end - pixels * 4 if suffix else start
        if memcmp(a+offset, b+offset, pixels*4):
            hi = pixels - 1
        else:
            lo = pixels
    return end - lo * 4 if suffix else start + lo * 4


def scroll_region(current, previous, stride, height):
    """Propose a vertical offset and its horizontal extent in bytes."""
    new, old = memoryview(current).cast('B'), memoryview(previous).cast('B')
    new_words, old_words = new.cast("I"), old.cast("I")
    band = min(384, stride)
    step = max(1, height // 48)
    # A single narrow sample avoids hashing an entire Retina framebuffer.
    # Try another column if the first one is blank or stationary.
    best, shift, anchor = 2, 0, 0
    for column in (4, 1, 5, 2, 6, 3, 7):
        left = 4 * (column * (stride - band) // 32)
        anchors = {}
        for i in range(left, height * stride, step * stride):
            key = zlib.crc32(new[i:i+band])
            if key != zlib.crc32(old[i:i+band]):
                anchors[key] = i // stride if key not in anchors else None
        if len(anchors) <= best:
            continue
        # A matching band must also have a matching first pixel. During
        # video playback most columns can skip hashing every previous row.
        # Only unique anchors participate in the vote below.
        first = left // 4
        pitch = stride // 4
        leading = {new_words[first + y * pitch] for y in anchors.values() if y is not None}
        if leading.isdisjoint(old_words[first::pitch]):
            continue
        votes = Counter()
        for i in range(left, height * stride, stride):
            target = anchors.get(zlib.crc32(old[i:i+band]))
            if target is not None:
                delta = i // stride - target
                if 0 < abs(delta) <= height // 2:
                    votes[delta] += 1
        if votes:
            delta = max(votes, key=lambda k: (votes[k], -abs(k)))
            if votes[delta] > best:
                best, shift, anchor = votes[delta], delta, left
        if best >= 9:
            break

    x1, x2 = 0, stride
    if not shift:
        return 0, x1, x2
    a, b = c.addressof(current), c.addressof(previous)
    # Narrow the moving interval at fixed sidebars. Only use a row whose
    # anchor moved, so a fixed header cannot shrink the interval.
    for y in range(max(0, -shift), min(height, height - shift), max(1, height // 16)):
        p, q = a + y * stride, b + (y + shift) * stride
        if not memcmp(p+x1, q+x1, x2-x1) or memcmp(p+anchor, q+anchor, band):
            continue
        if not memcmp(p+anchor, b+y*stride+anchor, band):
            continue
        x1 = equal_edge(p, q, x1, anchor, suffix=True)
        x2 = equal_edge(p, q, anchor, x2)
    return shift, x1, x2


def changed_columns(a, b, stride, rows, start, end):
    """Bound a run of changed rows. Only search outside the known dirty area."""
    left, right = end, start
    for _ in range(rows):
        if left > start and memcmp(a+start, b+start, left-start):
            left = equal_edge(a, b, start, left)
        if right < end and memcmp(a+right, b+right, end-right):
            right = equal_edge(a, b, right, end, suffix=True)
        if left == start and right == end:
            break
        a += stride
        b += stride
    return left, right


def add_run(runs, y, n, left, right):
    if (runs and runs[-1][0] + runs[-1][1] == y
            and runs[-1][2] == left and runs[-1][3] == right):
        runs[-1][1] += n
    else:
        runs.append([y, n, left, right])


def updates(current, previous, stride, height):
    """Verify moved pixels and both stationary margins before reusing them."""
    if previous is None:
        yield 0, height, 0, 0, stride
        return
    shift, x1, x2 = scroll_region(current, previous, stride, height)
    a, b = c.addressof(current), c.addressof(previous)
    partial = x1 != 0 or x2 != stride
    moves, changes, right_changes = [], [], []
    y = 0
    while y < height:
        i = y * stride
        # A floating button can narrow the sampled scroll region for the
        # entire page. Test full-width runs independently above and below it.
        n = min(32, height - y)
        while True:
            moved = shift and 0 <= y + shift <= height - n
            if moved and not memcmp(a+i, b+i+shift*stride, n*stride):
                add_run(moves, y, n, 0, stride)
            elif not memcmp(a+i, b+i, n*stride):
                break
            elif n > 1:
                n = 1
                continue
            elif partial and moved and not memcmp(a+i+x1, b+i+shift*stride+x1, x2-x1):
                # A scrollbar or overlay beside the moved pixels can change
                # independently. Repaint only the margins that changed.
                add_run(moves, y, n, x1, x2)
                if x1 and memcmp(a+i, b+i, x1):
                    add_run(changes, y, n, 0, x1)
                if x2 < stride and memcmp(a+i+x2, b+i+x2, stride-x2):
                    add_run(right_changes, y, n, x2, stride)
            else:
                add_run(changes, y, n, 0, stride)
            break
        y += n

    # Copy in memmove order, before painting any newly exposed rows.
    for y, n, left, right in (moves if shift > 0 else reversed(moves)):
        yield y, n, shift, left, right
    for y, n, start, end in changes + right_changes:
        left, right = changed_columns(a+y*stride, b+y*stride, stride, n, start, end)
        yield y, n, 0, left, right


def tight_length(size):
    result = bytearray()
    for _ in range(2):
        if size < 128:
            break
        result.append((size & 127) | 128)
        size >>= 7
    result.append(size)
    return result


def rectangles(current, plan, width, compressor):
    from PIL import Image
    stride = width * 4
    pixels = memoryview(current).cast('B')
    for y, rows, shift, x1, x2 in plan:
        if shift:
            yield pack('!HHHHiHH', x1 // 4, y, (x2 - x1) // 4, rows, 1, x1 // 4, y + shift)
            continue
        # Bound the Tight length even for an incompressible image. Keep
        # small patches lossless, but budget by pixels: a fast scroll can
        # reveal hundreds of thousands of pixels on a wide display.
        span = (x2 - x1) // 4
        large = rows * span > 48_000
        block = min(512, 512000 // span)
        for top in range(y, y + rows, block):
            n = min(block, y + rows - top)
            raw = pixels[top*stride+x1:(top+n)*stride]
            image = Image.frombytes('RGB', (span, n), raw, 'raw', 'BGRX', stride)
            if large:
                buf = io.BytesIO()
                image.save(buf, 'JPEG', quality=92, subsampling=0)
                data = buf.getvalue()
                yield pack('!HHHHiB', x1 // 4, top, span, n, 7, 0x90) + tight_length(len(data)) + data
            else:
                data = compressor.compress(image.convert('RGBA').tobytes()) + compressor.flush(zlib.Z_SYNC_FLUSH)
                yield pack('!HHHHiI', x1 // 4, top, span, n, 6, len(data)) + data


def update_strip(current, previous, stride, top, rows):
    """Compare only captured rows. The rest of the scratch buffer is stale."""
    offset = top * stride
    strip = c.c_ubyte * (stride * rows)
    new, old = strip.from_buffer(current, offset), strip.from_buffer(previous, offset)
    plan = [(top + y, n, shift, left, right)
            for y, n, shift, left, right in updates(new, old, stride, rows)]
    if plan:
        c.memmove(old, new, len(new))
    return previous, plan


class Screen:
    """Two private MIT-SHM buffers and damage-driven capture on one X connection."""

    def __init__(self):
        from Xlib import display, X
        from Xlib.ext import damage
        from Xlib.protocol import rq

        # python-xlib has DAMAGE but no MIT-SHM bindings.
        class Attach(rq.Request):
            _request = rq.Struct(rq.Card8('opcode'), rq.Opcode(1), rq.RequestLength(),
                                 rq.Card32('segment'), rq.Card32('shmid'), rq.Pad(4))

        class Detach(rq.Request):
            _request = rq.Struct(rq.Card8('opcode'), rq.Opcode(2), rq.RequestLength(),
                                 rq.Card32('segment'))

        class GetImage(rq.ReplyRequest):
            _request = rq.Struct(rq.Card8('opcode'), rq.Opcode(4), rq.RequestLength(),
                                 rq.Drawable('root'), rq.Pad(2), rq.Int16('y'), rq.Card16('width'),
                                 rq.Card16('height'), rq.Card32('planes'), rq.Opcode(X.ZPixmap),
                                 rq.Pad(3), rq.Card32('segment'), rq.Card32('offset'))
            _reply = rq.Struct(rq.ReplyCode(), rq.Card8('depth'), rq.Card16('sequence_number'),
                               rq.ReplyLength(), rq.Pad(4), rq.Card32('size'), rq.Pad(16))

        # XFixes returns the union of all damage, including changes after the
        # first notification. The event alone can miss later draws.
        class CreateRegion(rq.Request):
            _request = rq.Struct(rq.Card8('opcode'), rq.Opcode(5), rq.RequestLength(),
                                 rq.Card32('region'))

        class FetchRegion(rq.ReplyRequest):
            _request = rq.Struct(rq.Card8('opcode'), rq.Opcode(19), rq.RequestLength(),
                                 rq.Card32('region'))
            _reply = rq.Struct(rq.ReplyCode(), rq.Pad(1), rq.Card16('sequence_number'),
                               rq.ReplyLength(), rq.Pad(2), rq.Int16('y'), rq.Pad(2),
                               rq.Card16('height'), rq.Pad(16))

        self.display = display.Display()
        self.root = self.display.screen().root
        self.display.damage_query_version()
        self.damage = self.root.damage_create(damage.DamageReportNonEmpty)
        self.region = 0
        if self.display.has_extension('XFIXES') and self.display.xfixes_query_version().major_version >= 2:
            # One region per connection. X releases it on disconnect.
            self.region = self.display.display.allocate_resource_id()
            fixes = dict(display=self.display.display, region=self.region,
                         opcode=self.display.query_extension('XFIXES').major_opcode)
            CreateRegion(**fixes)
            self.bounds = lambda: FetchRegion(**fixes, defer=True)
        self.root.change_attributes(event_mask=X.StructureNotifyMask)
        self.extension = dict(display=self.display.display,
                              opcode=self.display.query_extension('MIT-SHM').major_opcode)
        self.attach, self.detach, self.read = Attach, Detach, GetImage
        self.segment = None
        self.size = None
        self.previous = None
        # Only the Debian capture process needs System V shared memory.
        self.libc = c.CDLL(None, use_errno=True)
        self.libc.shmat.restype = c.c_void_p
        self.libc.shmdt.argtypes = (c.c_void_p,)

    def resize(self, width, height):
        libc = self.libc
        if self.segment is not None:
            self.detach(**self.extension, segment=self.segment)
            self.display.display.free_resource_id(self.segment)
            libc.shmdt(self.address)
        size = width * height * 4
        if not 0 < size <= 128 << 20:
            raise ValueError('Unsupported display size')
        shmid = libc.shmget(0, size * 2, 0o600)
        if shmid < 0:
            raise OSError(c.get_errno())
        try:
            self.address = libc.shmat(shmid, None, 0)
        finally:
            # Linux permits attach after IPC_RMID. Even a killed viewer leaves
            # no segment once its X connection and process have gone away.
            libc.shmctl(shmid, 0, None)
        if self.address == c.c_void_p(-1).value:
            raise OSError(c.get_errno())
        self.segment = self.display.display.allocate_resource_id()
        self.attach(**self.extension, segment=self.segment, shmid=shmid)
        self.size = width, height
        self.previous = None
        self.buffers = [(c.c_ubyte * size).from_address(self.address + i * size) for i in range(2)]

    def capture(self, incremental):
        from Xlib.error import BadMatch
        while self.display.pending_events():
            self.display.next_event()
        # A speculative capture can be dropped by a slow viewer. Never change
        # its last delivered buffer until we have credit to send the update.
        region = self.region if incremental and self.previous is not None else 0
        self.display.damage_subtract(self.damage, parts=region)
        # Ask for bounds and geometry in the same X round trip.
        area = self.bounds() if region else None
        geometry = self.root.get_geometry()
        if area is not None:
            area.reply()
        size = geometry.width, geometry.height
        if self.size != size:
            self.resize(*size)
        current = self.buffers[0] if self.previous is self.buffers[1] else self.buffers[1]
        top, rows = 0, size[1]
        if area is not None and self.previous is not None:
            # Keep the full-frame scroll detector for large redraws.
            if 0 < area.height <= rows // 4 and 0 <= area.y <= rows - area.height:
                top, rows = area.y, area.height
        stride = size[0] * 4
        try:
            reply = self.read(**self.extension, root=self.root, y=top, width=size[0], height=rows,
                              planes=0xffffffff, segment=self.segment,
                              offset=c.addressof(current) - self.address + top * stride)
        except BadMatch:
            # The root shrank between GetGeometry and GetImage.
            self.size = self.previous = None
            return None
        if reply.depth != 24 or reply.size != stride * rows:
            raise ValueError('Unsupported framebuffer format')
        if rows < size[1]:
            return update_strip(current, self.previous, stride, top, rows)
        return current, list(updates(current, self.previous, stride, rows))


def read(stream, length):
    if length > 4 << 20:
        raise ValueError('Oversized message')
    data = stream.read(length)
    if len(data) != length:
        raise EOFError
    return data


def handshake(server, client, send, write):
    # Pass through the existing Xvnc RFB 3.8 VncAuth exchange. Never open
    # the X display until this exact server has accepted the viewer.
    version = b'RFB 003.008\n'
    if read(server, 12) != version:
        return False
    write(version)
    if read(client, 12) != version:
        return False
    send(version)
    if read(server, 2) != b'\x01\x02':
        return False
    write(b'\x01\x02')
    if read(client, 1) != b'\x02':
        return False
    send(b'\x02')
    write(read(server, 16))
    send(read(client, 16))
    status = read(server, 4)
    write(status)
    if status != bytes(4):
        length = read(server, 4)
        write(length + read(server, int.from_bytes(length, 'big')))
        return False
    send(read(client, 1))
    header = read(server, 24)
    write(header + read(server, int.from_bytes(header[-4:], 'big')))
    return True


def forward_inputs(client, send, wake):
    # Only the messages negotiated by the local noVNC viewer. Keep a tiny
    # incremental request outstanding for Xvnc's cursor and LED events.
    while True:
        kind = read(client, 1)[0]
        if kind == 3:
            request = read(client, 9)
            send(pack('!BBHHHH', 3, 1, 0, 0, 1, 1))
            wake.sendall(request[:1])
            continue
        if kind == 2:
            count = int.from_bytes(read(client, 3)[1:], 'big')
            encodings = unpack('!' + str(count) + 'i', read(client, count * 4))
            # The relay sends CopyRect, Tight and Zlib. Keep Xvnc itself
            # on Raw so its pixel stream cannot affect our decoders.
            allowed = (-239, -258, -261, -307, -308, -223, -316, -1063131698, -312)
            codes = [0] + [e for e in encodings if e in allowed]
            data = pack('!BH' + str(len(codes)) + 'i', 0, len(codes), *codes)
        elif kind == 6:
            data = read(client, 7)
            data += read(client, abs(int.from_bytes(data[3:], 'big', signed=True)))
        elif kind == 248:
            data = read(client, 8)
            data += read(client, data[-1])
        elif kind == 5:
            data = read(client, 5)
            if data[0] & 128:
                data += read(client, 1)
        elif kind == 0:
            data = read(client, 19)
            if data[3:16] != bytes.fromhex('2018000100ff00ff00ff000810'):
                raise ValueError('Unsupported pixel format')
        elif kind in (4, 255):
            data = read(client, 7 if kind == 4 else 11)
        else:
            raise ValueError('Unexpected client message')
        send(bytes([kind]) + data)


def forward_controls(server, write):
    while True:
        kind = read(server, 1)[0]
        if kind == 0:
            count = int.from_bytes(read(server, 3)[1:], 'big')
            rects = []
            for _ in range(count):
                header = read(server, 12)
                _, _, w, h, code = unpack('!HHHHi', header)
                if code == 0:
                    read(server, w * h * 4)
                    continue
                if code == -308:
                    screens = read(server, 4)
                    read(server, screens[0] * 16)
                    continue  # geometry accompanies the matching capture
                if code == -223:
                    continue
                if code == -239:
                    body = read(server, (w * 4 + (w + 7) // 8) * h)
                elif code == -307:
                    length = read(server, 4)
                    body = length + read(server, int.from_bytes(length, 'big'))
                elif code in (-258, -261, -316):
                    body = read(server, int(code == -261))
                else:
                    raise ValueError('Unexpected Xvnc encoding')
                rects.append(header + body)
            if rects:
                write(pack('!HH', 0, len(rects)) + b''.join(rects))
        elif kind in (3, 248):
            header = read(server, 7 if kind == 3 else 8)
            length = abs(int.from_bytes(header[3:], 'big', signed=True)) if kind == 3 else header[-1]
            write(bytes([kind]) + header + read(server, length))
        elif kind == 2:
            write(b'\x02')
        else:
            raise ValueError('Unexpected Xvnc message')


def frames(screen, requests, write):
    compressor = zlib.compressobj(1)
    size = None
    # The first request always needs the complete screen. Subsequent
    # requests can arrive before or after a damage notification.
    if not requests.recv(4096):
        return
    pending = True
    dropped = False
    while True:
        buffered = screen.previous is None or screen.display.pending_events()
        ready, _, _ = select.select([requests, screen.display], [], [], 0 if buffered else None)
        if requests in ready:
            batch = requests.recv(4096)
            if not batch:
                return
            pending = True
            if 0 in batch:
                screen.previous = None
        if screen.previous is not None and not screen.display.pending_events():
            continue
        captured = screen.capture(pending and not dropped)
        dropped = False
        if captured is None:
            continue
        # Capture and compare while the previous frame is being decoded.
        # Only commit the compressor and send after the viewer asks. If it
        # fell behind, replace the unsent snapshot with the latest one.
        width, height = screen.size
        current, plan = captured
        if not plan:
            continue
        if not pending:
            started = time.monotonic()
            batch = requests.recv(4096)
            if not batch:
                return
            pending = True
            if 0 in batch:
                plan = list(updates(current, None, width * 4, height))
            elif time.monotonic() - started > 1 / 60 and screen.display.pending_events():
                # Damage for the unsent frame was already subtracted. Compare
                # the entire next snapshot against the last delivered frame.
                dropped = True
                continue
        rects = list(rectangles(current, plan, width, compressor))
        if size != screen.size:
            size = screen.size
            rects.insert(0, pack('!HHHHi', 0, 0, *size, -223))
        write(pack('!HH', 0, len(rects)) + b''.join(rects))
        screen.previous = current
        pending = False


def run():
    os.environ['DISPLAY'] = ':' + open('display').read().strip()
    os.environ['XAUTHORITY'] = os.path.abspath('Xauthority')
    sock = socket.socket(socket.AF_UNIX)
    sock.connect('vnc.sock')
    server = sock.makefile('rb')
    client = os.fdopen(os.dup(0), 'rb')
    output = threading.Lock()

    def write(data):
        with output:
            remaining = memoryview(data)
            while remaining:
                remaining = remaining[os.write(1, remaining):]

    if not handshake(server, client, sock.sendall, write):
        return
    screen = Screen()
    requests, wake = socket.socketpair()

    def relay(fn, *args):
        try:
            fn(*args)
        except (EOFError, OSError):
            pass
        finally:
            wake.shutdown(socket.SHUT_WR)
            sock.shutdown(socket.SHUT_RDWR)

    # Input must not wait behind a full-page JPEG encode or a blocked writer.
    threading.Thread(target=relay, args=(forward_inputs, client, sock.sendall, wake), daemon=True).start()
    threading.Thread(target=relay, args=(forward_controls, server, write), daemon=True).start()
    frames(screen, requests, write)


if __name__ == '__main__':
    try:
        run()
    except (EOFError, BrokenPipeError):
        pass
