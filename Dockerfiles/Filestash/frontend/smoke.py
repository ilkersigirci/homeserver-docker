"""Exercise a built image with temporary storage on an isolated Docker network."""

import json
import os
import secrets
import subprocess
import sys
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path
from urllib.request import urlopen

import bcrypt
from playwright.sync_api import expect, sync_playwright


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True).strip()


@contextmanager
def instance(image, root):
    config = root / "config"
    config.mkdir()
    (config / "config.json").write_text(json.dumps({
        "general": {"editor": "base"},
        "connections": [{"type": "local", "label": "Local"}],
        "middleware": {"identity_provider": {"params": {}}, "attribute_mapping": {"params": {}}},
        "features": {"video": {"enable_transcoder": False}, "sftp": {"enable": False}, "protection": {"enable_chromecast": False}},
    }))
    password = secrets.token_hex(24)
    os.environ.update(
        ADMIN_PASSWORD=bcrypt.hashpw(secrets.token_bytes(24), bcrypt.gensalt(5)).decode(),
        LOCAL_BACKEND_SECRET=password,
        FILESTASH_SECRET_KEY=secrets.token_hex(8),
    )
    name = "filestash-smoke-" + secrets.token_hex(6)
    user = f"{os.getuid()}:{os.getgid()}"
    tmp = f"uid={os.getuid()},gid={os.getgid()},mode=0755"
    themes = Path(__file__).resolve().parents[3] / "configs/filestash/themes"
    docker("network", "create", "--internal", name)
    try:
        docker(
            "run", "-d", "--name", name, "--network", name,
            "--read-only", "--user", user, "--cap-drop", "ALL",
            "--tmpfs", "/tmp", "--tmpfs", f"/app/data:{tmp}", "--tmpfs", f"/app/data/state:{tmp}",
            "-v", f"{config}:/app/data/state/config:ro", "-v", f"{root / 'files'}:/mnt",
            "-v", f"{themes}:/app/themes:ro", "-e", "FILESTASH_THEME=Drive",
            "-e", "ADMIN_PASSWORD", "-e", "LOCAL_BACKEND_SECRET", "-e", "FILESTASH_SECRET_KEY",
            "-e", "OTEL_SDK_DISABLED=true", image,
        )
        ip = docker("inspect", name, "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}")
        url = f"http://{ip}:8334"
        for _ in range(120):
            try:
                with urlopen(url + "/login", timeout=1):
                    break
            except OSError:
                time.sleep(0.25)
        else:
            subprocess.run(["docker", "logs", "--tail", "50", name], check=False)
            raise RuntimeError("Filestash did not start")
        yield url, password
    finally:
        docker("rm", "-f", name)
        docker("network", "rm", name)


def login(browser, url, password, mobile, errors):
    context = browser.new_context(
        base_url=url, is_mobile=mobile, has_touch=mobile, service_workers="block",
        viewport={"width": 390 if mobile else 1366, "height": 844},
        color_scheme="dark" if mobile else "light",
    )
    page = context.new_page()
    page.on("pageerror", errors.append)
    page.set_default_timeout(10000)
    page.goto("/login")
    expect(page.locator(".component_page_connect")).to_be_visible()
    res = context.request.post(
        "/api/session", headers={"X-Requested-With": "XmlHttpRequest", "Origin": url},
        data={"type": "local", "path": "/mnt/", "password": password},
    )
    assert res.ok
    page.goto("/files/")
    expect(page.locator(".file-manager-header")).to_be_visible()
    expect(page.locator('[data-action="new"]')).to_have_css("font-size", "0px")
    return page


def smoke(image, root):
    files = root / "files"
    files.mkdir()
    sample = "Notes #1 & ü.txt"
    (files / sample).write_text("Preview test")
    with instance(image, root) as (url, password), sync_playwright() as pw:
        browser = pw.chromium.launch(args=["--no-proxy-server", "--unsafely-treat-insecure-origin-as-secure=" + url])
        errors = []
        page = login(browser, url, password, False, errors)

        def action(name):
            page.locator(f'button[data-action="{name}"]').click()

        # The sidebar offers New on wide screens and the toolbar elsewhere.
        def new():
            page.locator('[popovertarget="file-menu-new"]:visible').click()

        def thing(name):
            return page.locator(".component_thing[href]").filter(has_text=name)

        for kind, name in [("folder", "Projects"), ("file", "Blank.txt")]:
            new()
            action("new-" + kind)
            field = page.locator("#newthing input[name=name]")
            expect(field).to_be_focused()
            field.fill(name)
            field.press("Enter")
            expect(thing(name)).to_be_visible()
        new()
        with page.expect_file_chooser() as upload:
            action("upload")
        with page.expect_response("**/api/files/save?**"):
            upload.value.set_files({"name": "Upload.txt", "mimeType": "text/plain", "buffer": b"ok"})
        page.reload()
        expect(thing("Upload.txt")).to_be_visible()
        assert (files / "Blank.txt").is_file() and (files / "Upload.txt").read_text() == "ok"
        expect(page.locator(".sidebar-storage small")).to_contain_text("used")

        row = thing("Projects")
        row.click(button="right")
        page.locator(".file-actions-menu:popover-open").get_by_text("Move", exact=True).click()
        expect(page.locator(".move-picker")).to_be_visible()
        page.keyboard.press("Escape")
        with page.expect_response("**/api/shortcuts/starred") as star:
            action("star")
        assert star.value.ok

        # After deselection, a permissions refresh must keep the combined menu.
        def disable_upload(route):
            response = route.fetch()
            data = response.json()
            data["permissions"]["can_upload"] = False
            route.fulfill(response=response, json=data)

        page.route("**/api/files/ls?**", disable_upload, times=1)
        page.get_by_role("button", name="Refresh files").click()
        expect(page.locator('[data-action="upload"]')).to_have_count(0)
        new()
        expect(page.locator('#file-menu-new [data-action="new-file"]')).to_be_visible()
        page.keyboard.press("Escape")

        # The row strip stars one file without selecting it.
        page.get_by_role("button", name="List layout").click()
        thing("Blank.txt").hover()
        quick = page.locator('.row-actions [data-quick="star"]')
        for label in ["Remove from Starred", "Add to Starred"]:
            with page.expect_response("**/api/shortcuts/starred") as star:
                quick.click()
            assert star.value.ok
            expect(quick).to_have_attribute("aria-label", label)
        name = page.locator('.list-header [data-sort="name"]')
        for arrow in ["up", "down", ""]:
            name.click()
            expect(name).to_have_attribute("data-arrow", arrow)

        page.locator(".sidebar-nav").get_by_text("Starred").click()
        expect(page).to_have_url(url + "/files/?list=starred")
        expect(thing("Projects")).to_be_visible()
        expect(page.locator(".component_thing[href]")).to_have_count(1)
        expect(thing("Projects").locator(".component_location")).to_have_count(1)
        expect(page.locator(".sidebar-new")).to_be_disabled()
        search = page.get_by_role("searchbox", name="Search in Starred")
        search.fill("absent")
        expect(page.locator(".component_thing[href]")).to_have_count(0)
        search.press("Escape")
        expect(page.locator(".component_thing[href]")).to_have_count(1)
        page.locator(".sidebar-root").click()
        expect(page).to_have_url(url + "/files/")

        row.locator(".component_checkbox").click()
        search = page.get_by_role("searchbox", name="Search this folder")
        search.fill("Notes")
        expect(search).to_have_value("Notes")
        search.press("Escape")

        with page.expect_response("**/api/shortcuts/recent") as recent:
            thing(sample).click()
        assert recent.value.ok
        expect(page.locator(".component_menubar .titlebar")).to_have_text(sample)
        page.context.close()

        # A clean mobile browser should see the same account's saved paths.
        page = login(browser, url, password, True, errors)
        new()
        expect(page.locator("#file-menu-new")).to_be_visible()
        page.keyboard.press("Escape")
        expect(page.locator("#file-menu-new")).to_be_hidden()
        action("starred")
        thing("Projects").click()
        expect(page).to_have_url(url + "/files/Projects/")
        action("starred")
        thing("Projects").locator(".component_checkbox").click()
        unsafe = '[data-action="delete"], [data-action="rename"], [data-action="share"]'
        expect(page.locator(unsafe)).to_have_count(0)
        expect(page.locator('[data-action="locate"]')).to_be_visible()
        action("unlist")
        expect(page.locator(".component_thing[href]")).to_have_count(0)
        assert (files / "Projects").is_dir()
        action("recent")
        thing(sample).click()
        expect(page.locator(".component_menubar .titlebar")).to_have_text(sample)
        share = page.request.put(
            "/api/share/readonly", data={"path": "/", "can_read": True},
            headers={"X-Requested-With": "XmlHttpRequest", "Origin": url},
        )
        assert share.ok
        page.context.clear_cookies()
        page.goto("/files/?share=readonly")
        expect(page.locator(".component_thing[href]").first).to_be_visible()
        expect(page.locator(".action.left button:visible")).to_have_count(0)
        expect(page.locator(".file-manager-admin")).to_have_count(0)
        assert not errors, errors
        browser.close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        smoke(sys.argv[1], Path(tmp))
    print("Filestash desktop and mobile smoke checks passed")
