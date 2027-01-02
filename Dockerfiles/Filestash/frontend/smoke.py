"""Check a running Filestash in Chromium: smoke.py URL PASSWORD FILES. dev.py runs it."""

import base64
import json
import sys
import zipfile
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import expect, sync_playwright

# Counts each moment the file list stands without its header or its New button.
WATCH = """() => {
    window.bare = 0;
    new MutationObserver(() => {
        const left = document.querySelector(".action.left");
        const folder = left?.querySelector("[data-action=starred]") && !left.querySelector("[data-action=root]");
        if (!document.querySelector(".file-manager-header") || (folder && !left.querySelector("[data-action=new]")))
            window.bare++;
    }).observe(document.body, { childList: true, subtree: true });
}"""

# A one-page book whose script rewrites the page.
BOOK = {
    "mimetype": "application/epub+zip",
    "META-INF/container.xml": """<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
        <rootfiles><rootfile full-path="book.opf" media-type="application/oebps-package+xml"/></rootfiles></container>""",
    "book.opf": """<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id">
        <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:identifier id="id">book</dc:identifier>
        <dc:title>Book</dc:title><dc:language>en</dc:language></metadata>
        <manifest><item id="page" href="page.xhtml" media-type="application/xhtml+xml"/></manifest>
        <spine><itemref idref="page"/></spine></package>""",
    "page.xhtml": """<html xmlns="http://www.w3.org/1999/xhtml"><head><title>Book</title></head><body>
        <p>Stored book</p><script>document.querySelector("p").textContent = "Script ran"</script></body></html>""",
}


def login(browser, url, password, mobile, errors):
    context = browser.new_context(
        base_url=url, is_mobile=mobile, has_touch=mobile, service_workers="block",
        user_agent="Mozilla/5.0 (Android 17; Mobile) Firefox/163.0" if mobile else None,
        viewport={"width": 390 if mobile else 1366, "height": 844},
        color_scheme="dark" if mobile else "light",
    )
    page = context.new_page()
    page.on("pageerror", errors.append)
    page.set_default_timeout(10000)
    page.goto("/login")
    # A password-based connection keeps the upstream login form.
    expect(page.locator(".component_page_connect form button.emphasis")).to_be_visible()
    res = context.request.post(
        "/api/session", headers={"X-Requested-With": "XmlHttpRequest", "Origin": url},
        data={"type": "local", "path": "/mnt/", "password": password},
    )
    assert res.ok
    with page.expect_response("**/api/files/ls?**compact=true*") as listing:
        page.goto("/files/")
    assert listing.value.ok
    assert all("metadata" not in row for row in listing.value.json()["results"])
    expect(page.locator(".file-manager-header")).to_be_visible()
    expect(page.locator('[data-action="new"]')).to_have_css("font-size", "0px")
    # The installed app's status bar takes the colour at the top of the page.
    top = page.locator(".component_filemanager_shell").evaluate("el => getComputedStyle(el).backgroundColor")
    expect(page.locator('meta[name="theme-color"]')).to_have_attribute("content", top)
    page.evaluate(WATCH)
    return page


def check_storage(context, *, share=False):
    # Use the local session, but present an SSO-only connection list.
    page = context.new_page()
    choices = [("s3", "S3"), ("local", "Local"), ("samba", "Samba"), ("gdrive", "Google Drive"), ("virtualfs", "MCP")]

    def mapped(route):
        data = route.fetch().json()
        data["result"].update(
            sso_only=True, auth=[label for _, label in choices],
            connections=[{"type": kind, "label": label} for kind, label in choices],
        )
        route.fulfill(json=data)

    page.route("**/api/config", mapped)
    page.route("**/api/session", lambda route: route.fulfill(json={
        "status": "ok", "result": {"is_authenticated": True, "backendID": "test", "backendType": "local"},
    }))
    # Inspect the browser navigation without contacting an identity provider.
    redirect = "**/api/session/auth/?**"
    page.route(redirect, lambda route: route.fulfill(status=204))
    page.goto("/files/Projects/")
    switch = page.get_by_role("button", name="Switch storage · Local")
    expect(switch).to_be_visible()
    # A different session in another tab invalidates this folder.
    page.evaluate('new BroadcastChannel("filestash::storage").postMessage("another-backend")')
    page.wait_for_url("**/files/")
    switch.click()
    menu = page.locator("#storage-menu")
    expect(menu.locator("[aria-current]")).to_have_text("Local")
    expect(menu.locator("[aria-current]")).to_be_disabled()
    expect(menu.locator("button:enabled").first).to_be_focused()
    if page.viewport_size["width"] > 480:
        page.set_viewport_size({"width": 320, "height": 640})
        expect(menu).to_be_in_viewport(ratio=1)
    page.keyboard.press("Escape")
    expect(menu).to_be_hidden()
    expect(switch).to_be_focused()
    switch.click()
    with page.expect_request(redirect) as req:
        menu.get_by_text("Google Drive").click()
    assert parse_qs(urlsplit(req.value.url).query) == {"action": ["redirect"], "label": ["Google Drive"]}

    page.goto("/login?next=/files/Notes%2B%C3%BC/")
    picker = page.locator(".storage-picker")
    expect(picker.locator("button")).to_have_text([label for _, label in choices])
    assert picker.evaluate("p => p.scrollWidth <= p.clientWidth")
    with page.expect_request(redirect) as req:
        picker.get_by_text("MCP").click()
    query = parse_qs(urlsplit(req.value.url).query)
    assert query["label"] == ["MCP"]
    assert json.loads(base64.b64decode(query["state"][0])) == {"next": "/files/Notes+ü/"}
    if share:
        page.goto("/files/?share=readonly")
        expect(page.locator(".file-manager-header")).to_be_visible()
        expect(page.locator("#storage-menu")).to_have_count(0)
    page.close()


def workspace_row(page, owner):
    page.route("**/api/files/ls?**", lambda route: route.fulfill(json={
        "status": "ok", "permissions": {}, "results": [{
            "name": "Plan.pdf", "type": "file", "size": -1,
            "metadata": {"google": "Docs", "openOriginal": owner},
        }],
    }), times=1)
    page.goto("/files/Workspace/")
    doc = page.locator('.component_thing[data-google="Docs"]')
    expect(doc.locator(".google-type")).to_have_text("Google Docs")
    if owner:
        expect(doc).to_have_attribute("href", "api/gdrive/open?path=%2FWorkspace%2FPlan.pdf")
    return doc


def check(url, password, files):
    """Check a running instance that stores its files in this folder."""
    sample = "Notes #1 & ü.txt"
    (files / sample).write_text("Preview test")
    (files / "Page.html").write_text("<p>Stored page</p>")
    with zipfile.ZipFile(files / "Book.epub", "w") as book:
        for name, text in BOOK.items():
            book.writestr(name, text)
    with sync_playwright() as pw:
        browser = pw.chromium.launch(args=["--no-proxy-server", "--unsafely-treat-insecure-origin-as-secure=" + url])
        errors = []
        page = login(browser, url, password, False, errors)

        def action(name):
            page.locator(f'button[data-action="{name}"]').click()

        # The sidebar offers New on wide screens and the toolbar elsewhere.
        # Its menu fills once Filestash knows what the folder allows.
        def new():
            expect(page.locator("#file-menu-new > *").first).to_be_attached()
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
        page.evaluate(WATCH)
        assert (files / "Blank.txt").is_file() and (files / "Upload.txt").read_text() == "ok"
        expect(page.locator(".sidebar-storage small")).to_contain_text("used")
        expect(page.locator('[data-bind="your-files"] [data-path="/Projects/"]')).to_be_attached()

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

        thing("Upload.txt").locator(".component_checkbox").click()
        action("move")
        picker = page.locator(".move-picker")
        with page.expect_response("**/api/files/ls?**compact=true*"):
            picker.get_by_role("button", name="Projects", exact=True).click()
        picker.get_by_role("button", name="Move here").click()
        expect(thing("Upload.txt")).to_have_count(0)
        assert (files / "Projects" / "Upload.txt").read_text() == "ok"

        # Filestash learns what a folder allows only after it opens it. A
        # selection left behind must not decide for the next folder.
        thing("Blank.txt").locator(".component_checkbox").click()
        thing("Projects").click()
        expect(page).to_have_url(url + "/files/Projects/")
        new()
        expect(page.locator('#file-menu-new [data-action="new-folder"]')).to_be_visible()
        page.keyboard.press("Escape")
        requests = []
        page.on("request", lambda req: requests.append(req.url))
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
        assert requests.count(url + "/api/shortcuts/starred") == 1
        with page.expect_response("**/api/shortcuts/starred"):
            page.get_by_role("button", name="Refresh files").click()
        assert requests.count(url + "/api/shortcuts/starred") == 2
        assert not any("/api/files/" in req for req in requests)
        page.locator(".sidebar-root").click()
        expect(page).to_have_url(url + "/files/")

        row.locator(".component_checkbox").click()
        search = page.get_by_role("searchbox", name="Search this folder")
        # The text inside the sample is deliberately absent from the index.
        with page.expect_response("**/api/files/search?**") as hits:
            search.fill("Previ")
            search.press("Enter")
        assert hits.value.json()["results"] == []
        search.fill("tes #1 & Ü")
        expect(page.locator(".component_thing[href]")).to_have_count(1)
        expect(thing(sample)).to_be_visible()
        # Select All uses the search result path, even below the open folder.
        search.fill("Upload.txt")
        expect(thing("Upload.txt")).to_be_visible()
        search.blur()
        page.keyboard.press("Control+a")
        expect(page.locator(".action.left a")).to_have_attribute("href", "api/files/cat?path=%2FProjects%2FUpload.txt")
        search.press("Escape")

        # The keyboard opens the row menu. Closing it keeps the row selected.
        more = row.locator(".component_action")
        more.press("Enter")
        expect(page.locator(".file-actions-menu:popover-open")).to_be_visible()
        page.keyboard.press("Escape")
        expect(more).to_be_focused()
        # A click on empty space lets go of the selection, also when it slips.
        selected = page.locator(".component_thing.selected")
        expect(selected).to_have_count(1)
        page.mouse.move(700, 800)
        page.mouse.down()
        page.mouse.move(706, 801)
        page.mouse.up()
        expect(selected).to_have_count(0)
        # A dragged box keeps what it took.
        page.mouse.move(700, 800)
        page.mouse.down()
        page.mouse.move(500, 300, steps=5)
        page.mouse.up()
        expect(selected).not_to_have_count(0)
        page.keyboard.press("Escape")
        expect(selected).to_have_count(0)

        assert page.evaluate("window.bare") == 0
        with page.expect_response("**/api/shortcuts/recent") as recent:
            thing(sample).click()
        assert recent.value.ok
        expect(page.locator(".component_menubar .titlebar")).to_have_text(sample)
        # A stored page opens without its scripts. Traefik, absent here, sandboxes them.
        page.goto("/view/Page.html")
        frame = page.locator(".component_htmlviewer iframe")
        expect(frame).to_have_attribute("sandbox", "")
        expect(frame.content_frame.locator("p")).to_have_text("Stored page")
        page.get_by_role("button", name="Run scripts").click()
        expect(frame).to_have_attribute("sandbox", "allow-scripts")
        expect(frame).to_have_attribute("src", "api/files/cat?path=%2FPage.html&render=sandbox")
        page.get_by_role("button", name="Edit source").click()
        expect(page.locator(".CodeMirror")).to_contain_text("Stored page")
        # The reader frames a book's markup inside Drive, so it runs none of its scripts.
        page.goto("/view/Book.epub")
        chapter = page.locator(".component_ebookviewer iframe")
        expect(chapter).to_have_attribute("sandbox", "allow-same-origin")
        expect(chapter.content_frame.locator("p")).to_have_text("Stored book")
        # External changes arrive through inotify. A search deep link, even
        # in grid mode, should never list this folder or request thumbnails.
        def wait_for_album(first_page_size):
            for _ in range(50):
                hits = page.request.get("/api/files/search?path=%2F&q=album", headers={"X-Requested-With": "XmlHttpRequest"})
                assert hits.ok
                if len(hits.json()["results"]) == first_page_size:
                    return
                page.wait_for_timeout(100)
            raise AssertionError("album changes were not indexed")

        samples = [files / "Projects" / f"album-{i:02}.jpg" for i in range(53)]
        for photo in samples:
            photo.touch()
        wait_for_album(50)
        requests.clear()
        page.goto("/files/Projects/?q=album")
        expect(page.locator(".component_thing[href]")).to_have_count(50)
        expect(page.locator(".sidebar-new")).to_be_disabled()
        page.get_by_role("button", name="Grid layout").click()
        page.locator(".search-pages").get_by_text("Next").click()
        expect(page.locator(".component_thing[href]")).to_have_count(3)
        page.get_by_role("button", name="List layout").click()
        expect(page.locator(".search-pages")).to_contain_text("Page 2")
        page.locator(".search-pages").get_by_text("Previous").click()
        expect(page.locator(".component_thing[href]")).to_have_count(50)
        assert sum("/api/files/search?" in req for req in requests) == 3
        # Refreshing the current search can produce an empty page. Old rows
        # must disappear even when the query text has not changed.
        for photo in samples:
            photo.unlink()
        wait_for_album(0)
        with page.expect_response("**/api/files/search?**") as hits:
            page.get_by_role("button", name="Refresh files").click()
        assert hits.value.json()["results"] == []
        expect(page.locator(".component_thing[href]")).to_have_count(0)
        assert not any("/api/files/ls?" in url or "/api/files/cat?" in url for url in requests)
        expect(workspace_row(page, True)).to_have_attribute("target", "_blank")
        preview = workspace_row(page, False)
        expect(preview).to_have_attribute("href", url + "/view/Workspace/Plan.pdf?google=Docs")
        assert preview.get_attribute("target") in (None, "_self")
        check_storage(page.context)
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
        expect(thing(sample)).to_be_visible()
        assert page.evaluate("window.bare") == 0
        thing(sample).click()
        expect(page.locator(".component_menubar .titlebar")).to_have_text(sample)
        # A mobile app may send new tabs to a browser without its session.
        assert workspace_row(page, True).get_attribute("target") in (None, "_self")
        headers = {"X-Requested-With": "XmlHttpRequest", "Origin": url}
        for name, permission in [("readonly", "can_read"), ("drop", "can_upload")]:
            share = page.request.put(
                "/api/share/" + name, data={"path": "/", permission: True}, headers=headers,
            )
            assert share.ok
        check_storage(page.context, share=True)
        page.context.clear_cookies()
        for name, content in [("empty", b""), ("upload", b"shared")]:
            endpoint = "/api/files/save?share=drop&path=/" + name
            assert page.request.post(endpoint, data=content, headers=headers).ok
            assert page.request.post(endpoint, data=b"replace", headers=headers).status == 409
            assert (files / name).read_bytes() == content
        page.goto("/files/?share=readonly")
        expect(page.locator(".component_thing[href]").first).to_be_visible()
        expect(page.locator(".action.left button:visible")).to_have_count(0)
        expect(page.locator(".file-manager-admin")).to_have_count(0)
        expect(page.locator(".file-manager-search")).to_be_hidden()
        # Exercise the admin UI without issuing an admin cookie to the test browser.
        page.route("**/admin/api/session", lambda route: route.fulfill(json={"status": "ok", "result": True}))
        page.route("**/admin/api/transfers", lambda route: route.fulfill(status=503))
        page.goto("/admin/transfers")
        status = page.locator(".admin-transfers [role=status]")
        expect(status).to_contain_text("Retrying")
        page.route("**/admin/api/transfers", lambda route: route.fulfill(json={"status": "ok", "results": []}))
        expect(status).to_have_text("No transfers in progress.")
        assert not errors, errors
        browser.close()
    print("Filestash desktop and mobile smoke checks passed")


if __name__ == "__main__":
    check(sys.argv[1], sys.argv[2], Path(sys.argv[3]))
