"""Run only with a local test venv, Mosquitto and the opt-in fixture.
No production data, configured broker, existing HA directory or device is used.
"""
import asyncio
from contextlib import suppress
import json
import logging
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
from types import MappingProxyType

ROOT = Path(__file__).resolve().parents[1]
LOCAL = "127.0.0.1"


def only_loopback(event, args):
    # Paho binds an ephemeral source address before connecting to 127.0.0.1.
    if event == "socket.bind" and args[1] == ("", 0):
        return
    if event in ("socket.getaddrinfo", "socket.gethostbyname", "socket.gethostbyaddr"):
        if args[0] not in (LOCAL, "::1"):
            raise RuntimeError("unexpected network lookup")
    if event in ("socket.bind", "socket.connect", "socket.sendto", "socket.sendmsg") and isinstance(args[1], tuple):
        if args[1][0] not in (LOCAL, "::1"):
            raise RuntimeError("unexpected non-loopback socket")


TRAFFIC = {"download_interval_bytes wan": "550", "upload_interval_bytes wan": "120",
           "download_bytes_per_second wan": "110", "upload_bytes_per_second wan": "24"}
INITIAL = {**TRAFFIC, "wan_down": "off", "loss_percent": "0",
           **dict.fromkeys(("dns_down", "ipv6_down", "rtt_milliseconds", "jitter_milliseconds",
                            "redials_last_hour"), "unavailable")}


def retained_topics(broker_port, password):
    # A new clean session observes only retained data. A non-retained marker
    # queued after SUBACK bounds the replay, including an empty result.
    import paho.mqtt.client as mqtt
    client = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2)
    client.username_pw_set("consumer", password)
    marker = "audit/" + secrets.token_hex(12)
    result = {}
    complete = False

    def connected(c, userdata, flags, reason, properties):
        assert not reason.is_failure
        assert c.subscribe("#", qos=1)[0] == mqtt.MQTT_ERR_SUCCESS

    def subscribed(c, userdata, mid, reasons, properties):
        assert reasons and not any(r.is_failure for r in reasons)
        assert c.publish(marker, "end", qos=1).rc == mqtt.MQTT_ERR_SUCCESS

    def received(c, userdata, message):
        nonlocal complete
        if message.topic == marker:
            complete = True
        elif message.retain and message.topic.startswith(("wrtflow/", "homeassistant/sensor/",
                                                           "homeassistant/binary_sensor/")):
            assert len(result) < 64 and len(message.payload) <= 65536
            result[message.topic] = message.payload

    client.on_connect, client.on_subscribe, client.on_message = connected, subscribed, received
    client.connect_timeout = 3
    client.connect(LOCAL, broker_port)
    try:
        deadline = time.monotonic() + 5
        while not complete:
            assert time.monotonic() < deadline, "retained replay timeout"
            assert client.loop(.1) == mqtt.MQTT_ERR_SUCCESS
    finally:
        client.disconnect()
    return result


def check_retained(topics, expected, registry):
    if not expected:
        assert not topics, f"{len(topics)} retained topics after cleanup"
        return
    prefix = "wrtflow/wrtflow_lab/"
    assert topics.pop(prefix + "availability") == b"online"
    metrics = json.loads(topics.pop(prefix + "metrics"))
    live = {name: {"off": "0", "on": "1"}.get(value, value)
            for name, value in expected.items() if value != "unavailable"}
    assert len(metrics) == len(live)
    assert {(p["name"] + " " + p["entity"]).strip(): str(p["value"]) for p in metrics} == live
    configs = [k for k in topics if k.endswith("/config")]
    assert len(configs) == len(expected) == len(registry)
    assert {registry[k].original_name for k in registry} == set(expected)
    for topic in configs:
        cfg = json.loads(topics.pop(topic))
        entry = registry[cfg["unique_id"]]
        name = entry.original_name
        assert name == cfg["name"]
        suffix = entry.unique_id.removeprefix("wrtflow_lab_")
        assert topic == f"homeassistant/{entry.domain}/wrtflow_lab/{suffix}/config"
        state = prefix + suffix + "/state"
        assert cfg["state_topic"] == state
        assert topics.pop(state + "/availability") == (b"online" if name in live else b"offline")
        if name in live:
            assert topics.pop(state).decode() == live[name]
    assert not topics, f"{len(topics)} unexpected retained topics"


def port():
    with socket.socket() as s:
        s.bind((LOCAL, 0))
        return s.getsockname()[1]


async def await_condition(reason, test):
    for _ in range(300):
        if test():
            return
        await asyncio.sleep(.05)
    raise AssertionError(reason)


async def discovery(directory, broker_port, control, password):
    from homeassistant import bootstrap, config_entries, core, loader
    from homeassistant.helpers import device_registry as dr, entity_registry as er
    cfg = {"http": {"server_host": LOCAL, "server_port": port()}}
    (directory / "configuration.yaml").write_text(json.dumps(cfg))
    hass = core.HomeAssistant(str(directory))
    loader.async_setup(hass)
    hass.config.skip_pip = True
    try:
        # Load the real core, registry, HTTP dependency and MQTT integration.
        # Avoid bootstrapping unrelated integrations, discovery or analytics.
        hass.config_entries = config_entries.ConfigEntries(hass, cfg)
        await loader.async_get_custom_components(hass)
        assert await bootstrap.async_load_base_functionality(hass)
        for domain in sorted(bootstrap.CORE_INTEGRATIONS):
            assert await bootstrap.async_setup_component(hass, domain, cfg), domain
        await bootstrap.async_process_ha_core_config(hass, {})
        assert await bootstrap.async_setup_component(hass, "http", cfg)
        entry = config_entries.ConfigEntry(
            data={"broker": LOCAL, "port": broker_port, "protocol": "5",
                  "username": "consumer", "password": password},
            options={}, subentries_data=None, domain="mqtt", title="WRTFlow test", version=2, minor_version=1,
            unique_id=None, source=config_entries.SOURCE_USER,
            discovery_keys=MappingProxyType({}))
        await hass.config_entries.async_add(entry)
        assert entry.state == config_entries.ConfigEntryState.LOADED, (entry.state, entry.reason)
        await hass.async_start()
        entities = er.async_get(hass)
        devices = dr.async_get(hass)

        def registered():
            return {e.unique_id: e for e in entities.entities.values()
                    if e.platform == "mqtt" and e.unique_id.startswith("wrtflow_lab_")}

        def read():
            return {e.original_name: state.state for e in registered().values()
                    if (state := hass.states.get(e.entity_id)) is not None}

        async def verify(expected):
            await await_condition("complete entity readings", lambda: read() == expected)
            topics = await asyncio.to_thread(retained_topics, broker_port, password)
            count = len(topics)
            check_retained(topics, expected, registered())
            print("PASS", len(expected), "HA readings,", count, "retained messages", flush=True)

        async def removed(entries, device_id):
            await await_condition("cleanup", lambda: not registered())
            await await_condition("HA state and device removal", lambda:
                all(hass.states.get(e.entity_id) is None for e in entries.values()) and
                devices.async_get(device_id) is None)
            await verify({})

        try:
            await await_condition("retained discovery", lambda:
                read().get("download_interval_bytes wan") == "550" and
                read().get("upload_interval_bytes wan") == "120" and
                read().get("wan_down") == "off" and read().get("loss_percent") == "0")
            await verify(INITIAL)
            first = registered()
            assert len(first) == 11
            assert {e.domain for e in first.values()} == {"sensor", "binary_sensor"}
            members = {e.device_id for e in first.values()}
            assert len(members) == 1 and None not in members
            device = devices.async_get(next(iter(members)))
            assert device.name == "WRTFlow wrtflow_lab"
            print("PASS retained discovery, 11 entities, one HA device", flush=True)
            await control("loss")
            await await_condition("individual availability", lambda:
                read().get("loss_percent") == "unavailable" and read().get("wan_down") == "off")
            await control("down")
            await await_condition("recovery", lambda:
                read().get("wan_down") == "on" and read().get("loss_percent") == "100")
            await control("disconnect")
            await await_condition("last will", lambda:
                len(read()) == 11 and set(read().values()) == {"unavailable"})
            await control("up")
            await await_condition("reconnect", lambda:
                read().get("wan_down") == "off" and read().get("loss_percent") == "0")
            assert registered().keys() == first.keys()
            print("PASS individual availability, binary state, will, reconnect and stable IDs", flush=True)
            await control("traffic")
            await await_condition("group deselection", lambda:
                len(registered()) == 4 and read().get("download_bytes_per_second wan") == "110")
            await verify(TRAFFIC)
            await await_condition("deselected states removed", lambda:
                all(hass.states.get(e.entity_id) is None for e in first.values()
                    if e.original_name not in TRAFFIC))
            assert {e.device_id for e in registered().values()} == {device.id}
            await control("cleanup")
            await removed(first, device.id)
            print("PASS selective removal and full cleanup", flush=True)
            # Exercise Apply -> Run -> publish, the real 15-second ticker and
            # checkpointed cleanup with a smaller selection than the manifest.
            await control("schedule")
            await verify(INITIAL)
            scheduled = registered()
            assert scheduled.keys() == first.keys()
            ids = {e.device_id for e in scheduled.values()}
            assert len(ids) == 1 and None not in ids
            await control("next")
            async with asyncio.timeout(25):
                while read().get("loss_percent") != "75":
                    await asyncio.sleep(.1)
            await verify(dict(INITIAL, wan_down="on", loss_percent="75"))
            await control("receipt")
            await control("clear")
            await removed(scheduled, ids.pop())
            print("PASS scheduled publish, periodic update and persisted cleanup", flush=True)
            assert await hass.config_entries.async_unload(entry.entry_id)
        except Exception:
            print("Local fixture registry", len(registered()), read())
            raise
    finally:
        await hass.async_stop(force=True)


async def main(work, binary):
    from homeassistant.const import __version__
    broker_port = port()
    config = work / "mosquitto.conf"
    pub, sub = secrets.token_hex(24), secrets.token_hex(24)
    users = work / "users"
    users.write_text(f"publisher:{pub}\nconsumer:{sub}\n")
    users.chmod(0o600)
    subprocess.run(["mosquitto_passwd", "-U", users], check=True, timeout=10)
    # In a new user namespace only the invoking uid (mapped to root) exists.
    user = "user root\n" if sys.platform == "linux" and os.geteuid() == 0 else ""
    config.write_text(user + f"listener {broker_port} {LOCAL}\nallow_anonymous false\n"
                      "password_file users\npersistence false\nlog_type error\n")
    broker = await asyncio.create_subprocess_exec("mosquitto", "-c", str(config),
                                                  cwd=work, stdout=subprocess.DEVNULL)
    child = None
    try:
        for _ in range(100):
            if broker.returncode is not None:
                raise RuntimeError("Mosquitto terminated during startup")
            try:
                reader, writer = await asyncio.open_connection(LOCAL, broker_port)
            except OSError:
                await asyncio.sleep(.05)
                continue
            writer.close()
            await writer.wait_closed()
            break
        else:
            raise RuntimeError("No local broker")
        child = await asyncio.create_subprocess_exec(
            binary, "-test.run=^TestMosquittoDiscoveryFixture$", "-test.timeout=100s",
            env={**os.environ, "WRTFLOW_TEST_MQTT_PORT": str(broker_port)},
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, cwd=work)

        async def control(command):
            child.stdin.write((command+"\n").encode())
            await child.stdin.drain()
            line = await asyncio.wait_for(child.stdout.readline(), timeout=10)
            assert line.decode().strip() == "ok " + command, line

        child.stdin.write((pub+"\n").encode())
        await control("up")
        print("Home Assistant", __version__, "on loopback", flush=True)
        await discovery(work, broker_port, control, sub)
        child.stdin.write(b"stop\n")
        await child.stdin.drain()
        assert await asyncio.wait_for(child.wait(), 5) == 0
    finally:
        for process in (child, broker):
            if process is not None and process.returncode is None:
                with suppress(ProcessLookupError):
                    process.kill()
                await process.wait()


def isolated():
    logging.basicConfig(level=logging.WARNING)
    sys.addaudithook(only_loopback)
    if sys.platform == "linux" and {name for _, name in socket.if_nameindex()} != {"lo"}:
        raise SystemExit("Expected a loopback-only network namespace")
    with tempfile.TemporaryDirectory() as d:
        work = Path(d).resolve()
        binary = work / "mqtt-fixture"
        subprocess.run(["go", "test", "-c", "-race", "-tags", "wrtflow_mosquitto",
                        "-o", binary, "./daemon"], cwd=ROOT, check=True, timeout=180)
        asyncio.run(asyncio.wait_for(main(work, binary), timeout=90))


def launcher():
    # Keep the compiler, HA imports, Go fixture and broker under the same
    # outbound policy. A Python audit hook alone cannot confine subprocesses.
    command = [sys.executable, "-I", "-B", "-c",
               "import runpy,sys; runpy.run_path(sys.argv[1])['isolated']()", str(Path(__file__).resolve())]
    if sys.platform == "darwin":
        policy = ('(version 1)(allow default)(deny network-outbound)'
                  '(allow network-outbound (remote ip "localhost:*") (remote unix-socket))')
        return ["/usr/bin/sandbox-exec", "-p", policy, *command]
    if sys.platform == "linux":
        # Also accept CI containers started with --network=none.
        if {name for _, name in socket.if_nameindex()} == {"lo"}:
            return command
        if not shutil.which("unshare") or not shutil.which("ip"):
            raise SystemExit("Require unshare and iproute2 or a loopback-only container")
        # Only bring up lo after unshare has created the private network.
        return ["unshare", "--user", "--map-root-user", "--net", "--",
                "sh", "-ec", 'ip link set dev lo up && exec "$@"', "fixture", *command]
    raise SystemExit("Local HA isolation requires macOS or Linux")


if __name__ == "__main__":
    if not __debug__ or not all(shutil.which(f) for f in ("mosquitto", "mosquitto_passwd")):
        raise SystemExit("Python assertions, mosquitto and mosquitto_passwd required")
    with tempfile.TemporaryDirectory() as home:
        env = dict(PATH=os.environ["PATH"], HOME=home, TMPDIR=home, LANG="C",
                   GOPROXY="off", GOTOOLCHAIN="local", GOSUMDB="off", GOENV="off",
                   GOTELEMETRY="off", GOMAXPROCS="2", GOCACHE=str(Path(home) / "go-cache"))
        subprocess.run(launcher(), env=env, check=True)
