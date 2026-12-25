#!/usr/bin/env python3
"""Pretend TVs for testing the remote: Google TV, Samsung, LG and Roku.

The Google TV speaks through androidtvremote2's own message definitions, so it
checks TrickCast's hand-written ones. Needs: pip install androidtvremote2 websockets pyopenssl

  test_tv.py                 each TV on its own address, 127.0.0.2 to 127.0.0.5
  test_tv.py --android-only  a Google TV on every address, for the emulator

What the TVs were told is at http://127.0.0.1:8999/log, one JSON list of [tv, what, detail...].
"""
import argparse, asyncio, base64, datetime, hashlib, json, ssl, tempfile
from cryptography import x509
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import rsa
from cryptography.x509.oid import NameOID
from google.protobuf.internal.decoder import _DecodeVarint
from google.protobuf.internal.encoder import _VarintBytes
from androidtvremote2.polo_pb2 import OuterMessage, Options
from androidtvremote2.remotemessage_pb2 import RemoteKeyCode, RemoteMessage, RemoteDirection
import websockets

LOG = []
def note(*what):
    LOG.append(list(what))
    print(json.dumps(what), flush=True)


def make_certificate(common_name):
    key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
    name = x509.Name([x509.NameAttribute(NameOID.COMMON_NAME, common_name)])
    now = datetime.datetime.now(datetime.timezone.utc)
    cert = (x509.CertificateBuilder().subject_name(name).issuer_name(name).public_key(key.public_key()).serial_number(7)
            .not_valid_before(now - datetime.timedelta(days=1)).not_valid_after(now + datetime.timedelta(days=99)).sign(key, hashes.SHA256()))
    return cert, key


def tls(common_name):
    cert, key = make_certificate(common_name)
    file = tempfile.NamedTemporaryFile(suffix=".pem", delete=False)
    file.write(cert.public_bytes(serialization.Encoding.PEM) + key.private_bytes(
        serialization.Encoding.PEM, serialization.PrivateFormat.TraditionalOpenSSL, serialization.NoEncryption()))
    file.close()
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(file.name)
    return context


async def receive(reader, kind):
    size = b""
    while not size or size[-1] & 0x80:
        size += await reader.readexactly(1)
    message = kind()
    message.ParseFromString(await reader.readexactly(_DecodeVarint(size, 0)[0]))
    return message


def send(writer, message):
    writer.write(_VarintBytes(message.ByteSize()) + message.SerializeToString())


class GoogleTV:
    """Shows a code that ends in B2C3; the first two letters depend on who is pairing."""

    def __init__(self, cert):
        self.cert, self.known = cert, set()

    @staticmethod
    def their_certificate(writer):
        der = writer.get_extra_info("ssl_object").getpeercert(True)
        return x509.load_der_x509_certificate(der) if der else None

    def code_for(self, client):
        h = hashlib.sha256()
        for cert in (client, self.cert):
            n = cert.public_key().public_numbers()
            for v in (n.n, n.e):
                h.update(v.to_bytes((v.bit_length() + 7) // 8, "big"))
        h.update(bytes.fromhex("B2C3"))
        return h.digest()

    async def pairing(self, reader, writer):
        client = self.their_certificate(writer)
        def reply():
            m = OuterMessage(); m.protocol_version = 2; m.status = OuterMessage.STATUS_OK
            return m
        try:
            m = await receive(reader, OuterMessage)
            assert m.pairing_request.service_name == "atvremote" and m.status == OuterMessage.STATUS_OK, m
            note("android", "pairing", m.pairing_request.client_name)
            r = reply(); r.pairing_request_ack.server_name = "test"; send(writer, r)
            m = await receive(reader, OuterMessage)
            assert m.options.preferred_role == Options.ROLE_TYPE_INPUT and m.options.input_encodings[0].symbol_length == 6, m
            r = reply(); r.options.preferred_role = Options.ROLE_TYPE_OUTPUT
            e = r.options.output_encodings.add(); e.type = Options.Encoding.ENCODING_TYPE_HEXADECIMAL; e.symbol_length = 6; send(writer, r)
            m = await receive(reader, OuterMessage)
            assert m.configuration.encoding.type == Options.Encoding.ENCODING_TYPE_HEXADECIMAL and m.configuration.client_role == Options.ROLE_TYPE_INPUT, m
            r = reply(); r.configuration_ack.SetInParent(); send(writer, r)
            secret = self.code_for(client)
            note("android", "code", secret[:1].hex().upper() + "B2C3")
            m = await receive(reader, OuterMessage)
            assert m.secret.secret == secret, "wrong secret"
            self.known.add(client.fingerprint(hashes.SHA256()))
            r = reply(); r.secret_ack.secret = secret; send(writer, r)
            await writer.drain()
            note("android", "paired")
            await asyncio.sleep(1)
        except (asyncio.IncompleteReadError, ConnectionError):
            pass
        finally:
            writer.close()

    async def remote(self, reader, writer):
        client = self.their_certificate(writer)
        if client is None or client.fingerprint(hashes.SHA256()) not in self.known:
            note("android", "refused")
            writer.close()
            return
        m = RemoteMessage()
        m.remote_configure.code1 = 639  # everything
        m.remote_configure.device_info.model = "Chromecast"; m.remote_configure.device_info.vendor = "Google"
        send(writer, m)
        volume, sound = 12, 0
        async def pings():
            n = 0
            while True:
                await asyncio.sleep(5)
                n += 1
                p = RemoteMessage(); p.remote_ping_request.val1 = n; send(writer, p)
        pinging = asyncio.create_task(pings())
        def tell_volume():
            v = RemoteMessage(); v.remote_set_volume_level.volume_level = volume; v.remote_set_volume_level.volume_max = 100; send(writer, v)
        try:
            while True:
                m = await receive(reader, RemoteMessage)
                if m.HasField("remote_configure"):
                    note("android", "active", m.remote_configure.code1)
                    r = RemoteMessage(); r.remote_set_active.SetInParent(); send(writer, r)
                elif m.HasField("remote_set_active"):
                    r = RemoteMessage(); r.remote_start.started = True; send(writer, r); tell_volume()
                    r = RemoteMessage(); r.remote_ime_key_inject.app_info.counter = 41; r.remote_ime_key_inject.app_info.app_package = "launcher"
                    r.remote_ime_key_inject.text_field_status.counter_field = 7; send(writer, r)
                elif m.HasField("remote_key_inject"):
                    name = RemoteKeyCode.Name(m.remote_key_inject.key_code)[8:]
                    note("android", "key", name, RemoteDirection.Name(m.remote_key_inject.direction))
                    if name in ("VOLUME_UP", "VOLUME_DOWN"):
                        volume += 1 if name == "VOLUME_UP" else -1; tell_volume()
                    if name == "SEARCH":
                        r = RemoteMessage(); r.remote_voice_begin.session_id = 5; r.remote_voice_begin.package_name = "assistant"; send(writer, r)
                elif m.HasField("remote_ime_batch_edit"):
                    e = m.remote_ime_batch_edit
                    note("android", "text", e.edit_info[0].text_field_status.value, e.ime_counter, e.field_counter, e.edit_info[0].text_field_status.end)
                elif m.HasField("remote_app_link_launch_request"):
                    note("android", "open", m.remote_app_link_launch_request.app_link)
                elif m.HasField("remote_voice_begin"):
                    sound = 0; note("android", "voice begin", m.remote_voice_begin.session_id)
                elif m.HasField("remote_voice_payload"):
                    size = len(m.remote_voice_payload.samples); assert 8192 <= size <= 20480 and m.remote_voice_payload.session_id == 5, size
                    sound += size
                elif m.HasField("remote_voice_end"):
                    note("android", "voice end", sound)
                elif m.HasField("remote_ping_response"):
                    pass
                else:
                    note("android", "unknown", str(m))
        except (asyncio.IncompleteReadError, ConnectionError):
            pass
        finally:
            pinging.cancel(); writer.close()


async def http(reader, writer, answer):
    try:
        line = (await reader.readline()).decode().split()
        while (await reader.readline()).strip():
            pass
        status, kind, body = answer(line[0], line[1])
        writer.write(f"HTTP/1.1 {status}\r\nContent-Type: {kind}\r\nContent-Length: {len(body.encode())}\r\nConnection: close\r\n\r\n{body}".encode())
        await writer.drain()
    except (IndexError, ConnectionError):
        pass
    finally:
        writer.close()


async def samsung(host):
    secure = tls("SmartViewSDK")
    def answer(method, path):
        if path.startswith("/api/v2/applications/"):
            app = path.rsplit("/", 1)[1]
            if app == "3201907018807":  # as on an older model
                return "404 Not Found", "application/json", "{}"
            note("samsung", "open", app)
            return "200 OK", "application/json", "{}"
        return "200 OK", "application/json", json.dumps({"device": {"name": "[TV] Bedroom", "modelName": "QA55Q60", "type": "Samsung SmartTV", "id": "uuid:s1",
            "wifiMac": "02:00:00:00:00:02", "TokenAuthSupport": "true", "PowerState": "on"}, "type": "Samsung SmartTV"})
    async def channel(ws):
        path = ws.request.path
        note("samsung", "asked", base64.b64decode(path.split("name=")[1].split("&")[0].replace("%3D", "=")).decode(), "token=998877" in path)
        await asyncio.sleep(0.5)
        await ws.send(json.dumps({"event": "ms.channel.connect", "data": {"clients": [], "id": "x", "token": "998877"}}))
        async for text in ws:
            m = json.loads(text); p = m["params"]
            if m["method"] == "ms.channel.emit":
                note("samsung", "emit", p["event"])
            elif p["TypeOfRemote"] == "SendRemoteKey":
                note("samsung", "key", p["DataOfCmd"], p["Cmd"])
            elif p["TypeOfRemote"] == "SendInputString":
                note("samsung", "text", base64.b64decode(p["Cmd"]).decode())
            else:
                note("samsung", p["TypeOfRemote"])
    await asyncio.start_server(lambda r, w: http(r, w, answer), host, 8001)
    await websockets.serve(channel, host, 8002, ssl=secure)


async def lg(host):
    secure = tls("LGwebOSTV")
    async def serve(ws):
        if ws.request.path == "/pointer":
            async for text in ws:
                assert text.endswith("\n\n"), text
                note("lg", *text.strip().split("\n"))
            return
        async for text in ws:
            m = json.loads(text)
            async def say(kind, **payload):
                await ws.send(json.dumps({"type": kind, "id": m["id"], "payload": payload}))
            if m["type"] == "hello":
                await say("hello", protocolVersion=1, deviceType="tv", deviceOS="webOS", deviceUUID="lg1")
            elif m["type"] == "register":
                if "signed" in m["payload"]["manifest"]:  # as on a newer model
                    await ws.send(json.dumps({"type": "error", "id": m["id"], "error": "403 bad signature", "payload": {}})); continue
                key = m["payload"].get("client-key")
                note("lg", "register", key)
                if key != "lgkey":
                    await say("response", pairingType="PROMPT", returnValue=True); await asyncio.sleep(0.5)
                await ws.send(json.dumps({"type": "registered", "id": m["id"], "payload": {"client-key": "lgkey"}}))
            else:
                uri = m["uri"].removeprefix("ssap://")
                if uri.endswith("getPointerInputSocket"): await say("response", socketPath=f"wss://{host}:3001/pointer")
                elif uri.endswith("getSystemInfo"): await say("response", modelName="OLED55C1")
                elif uri.endswith("getinfo"): await say("response", wiredInfo={"macAddress": "02:00:00:00:00:03"}, wifiInfo={"macAddress": "02:00:00:00:00:04"})
                elif uri.endswith("getVolume"): await say("response", volumeStatus={"volume": 9, "maxVolume": 100, "muteStatus": False})
                elif uri.endswith("getPowerState"): await say("response", state="Active")
                elif uri.endswith("listLaunchPoints"): await say("response", launchPoints=[{"id": "zed", "title": "Zed"}, {"id": "netflix", "title": "Netflix"}, {"id": "youtube.leanback.v4", "title": "YouTube"}])
                else:
                    note("lg", uri, m["payload"])
                    if uri == "system/turnOff": await ws.close()
    await websockets.serve(serve, host, 3001, ssl=secure)


async def roku(host):
    def answer(method, path):
        if path == "/query/device-info":
            return "200 OK", "text/xml", "<device-info><serial-number>R1</serial-number><user-device-name>Kitchen</user-device-name><friendly-model-name>Roku Express</friendly-model-name><wifi-mac>02:00:00:00:00:05</wifi-mac><is-tv>true</is-tv><power-mode>PowerOn</power-mode></device-info>"
        if path == "/query/apps":
            return "200 OK", "text/xml", '<apps><app id="12" type="appl">Netflix</app><app id="837">YouTube</app></apps>'
        note("roku", method, path)
        return "200 OK", "text/plain", ""
    await asyncio.start_server(lambda r, w: http(r, w, answer), host, 8060)


async def google(host):
    # Python cannot ask for a certificate and accept any, so OpenSSL's own verify callback is needed.
    from OpenSSL import SSL
    cert, key = make_certificate("atvremote/test/test/Lounge TV/02:00:00:00:00:01")
    tv = GoogleTV(cert)
    context = SSL.Context(SSL.TLS_SERVER_METHOD)
    context.use_certificate(tv.cert); context.use_privatekey(key)
    context.set_verify(SSL.VERIFY_PEER, lambda *_: True)

    def serve(handler):
        async def accept(reader, writer):
            connection = SSL.Connection(context, None); connection.set_accept_state()
            inner = asyncio.StreamReader()
            class Out:
                def write(self, data): connection.send(data); self.flush()
                def flush(self):
                    try:
                        while True: writer.write(connection.bio_read(65536))
                    except SSL.WantReadError: pass
                async def drain(self): await writer.drain()
                def close(self):
                    try: connection.shutdown(); self.flush()
                    except SSL.Error: pass
                    writer.close()
                def get_extra_info(self, _): return self
                def getpeercert(self, _):
                    cert = connection.get_peer_certificate(as_cryptography=True)
                    return cert.public_bytes(serialization.Encoding.DER) if cert else None
            out, task, shaken = Out(), None, False
            try:
                while data := await reader.read(65536):
                    connection.bio_write(data)
                    if not shaken:
                        try: connection.do_handshake(); shaken = True; task = asyncio.create_task(handler(inner, out))
                        except SSL.WantReadError: pass
                        out.flush()
                    if shaken:
                        try:
                            while True: inner.feed_data(connection.recv(65536))
                        except (SSL.WantReadError, SSL.ZeroReturnError): pass
                        out.flush()
            except (SSL.Error, ConnectionError) as e:
                note("android", "tls", str(e))
            inner.feed_eof()
            if task: await asyncio.wait([task], timeout=2)
            writer.close()
        return accept
    await asyncio.start_server(serve(tv.remote), host, 6466)
    await asyncio.start_server(serve(tv.pairing), host, 6467)


async def main():
    options = argparse.ArgumentParser(); options.add_argument("--android-only", action="store_true")
    if options.parse_args().android_only:
        await google("0.0.0.0")
    else:
        await google("127.0.0.2"); await samsung("127.0.0.3"); await lg("127.0.0.4"); await roku("127.0.0.5")
    await asyncio.start_server(lambda r, w: http(r, w, lambda *_: ("200 OK", "application/json", json.dumps(LOG))), "0.0.0.0", 8999)
    print("ready", flush=True)
    await asyncio.Event().wait()

if __name__ == "__main__":
    asyncio.run(main())
