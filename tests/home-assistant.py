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
from types import MappingProxyType

from homeassistant import bootstrap, config_entries, core, loader
from homeassistant.const import __version__
from homeassistant.helpers import device_registry as dr, entity_registry as er

ROOT = Path(__file__).resolve().parents[1]
LOCAL = "127.0.0.1"


def only_loopback(event, args):
    # Paho binds an ephemeral source address before connecting to 127.0.0.1.
    if event == "socket.bind" and args[1] == ("", 0):
        return
    if event in ("socket.bind", "socket.connect") and isinstance(args[1], tuple):
        if args[1][0] not in (LOCAL, "::1"):
            raise RuntimeError("unexpected non-loopback socket")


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

        try:
            await await_condition("retained discovery", lambda:
                read().get("download_interval_bytes wan") == "550" and
                read().get("upload_interval_bytes wan") == "120" and
                read().get("wan_down") == "off" and read().get("loss_percent") == "0")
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
            await control("cleanup")
            await await_condition("cleanup", lambda: not registered())
            print("PASS selective removal and full cleanup", flush=True)
            assert await hass.config_entries.async_unload(entry.entry_id)
        except Exception:
            print("Local fixture registry", len(registered()), read())
            raise
    finally:
        await hass.async_stop(force=True)


async def main(work, binary):
    broker_port = port()
    config = work / "mosquitto.conf"
    pub, sub = secrets.token_hex(24), secrets.token_hex(24)
    users = work / "users"
    users.write_text(f"publisher:{pub}\nconsumer:{sub}\n")
    users.chmod(0o600)
    subprocess.run(["mosquitto_passwd", "-U", users], check=True, timeout=10)
    config.write_text(f"listener {broker_port} {LOCAL}\nallow_anonymous false\n"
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


if __name__ == "__main__":
    if not __debug__ or not all(shutil.which(f) for f in ("mosquitto", "mosquitto_passwd")):
        raise SystemExit("Python assertions, mosquitto and mosquitto_passwd required")
    logging.basicConfig(level=logging.WARNING)
    sys.addaudithook(only_loopback)
    with tempfile.TemporaryDirectory() as d:
        work = Path(d).resolve()
        binary = work / "mqtt-fixture"
        subprocess.run(["go", "test", "-c", "-race", "-tags", "wrtflow_mosquitto",
                        "-o", binary, "./daemon"], cwd=ROOT, check=True, timeout=180)
        asyncio.run(asyncio.wait_for(main(work, binary), timeout=90))
