# ogweb for Firefox: build, local install and AMO submission kit

Everything to build the Firefox package of `ogweb` and submit it to addons.mozilla.org
(AMO). The port contract and fixed values live in `.ogcode/specs/firefox-port.md`;
this page is the operator guide and the reviewer-facing kit.

After every change to the extension, bump `version` in
`browser-extension/manifest.json` (the single source of truth), then
`make extension-firefox` and upload the zip it prints.

## What this build is

One codebase, two builds. The Firefox package ships the same `background.js`, side
panel and icons as the Chrome package, plus a generated Firefox manifest and a second
background script, `firefox-driver.js`.

Firefox 128 or newer runs the extension as MV3, but it has no equivalent of
`chrome.debugger` (CDP), so the drive layer is replaced, not the page logic. Every
page interaction in `background.js` already goes through two seams, `evalIn` and
`dbgSend`. `firefox-driver.js` loads in the same background global scope and
reassigns those seams:

- `evalIn` becomes `chrome.scripting.executeScript` evaluating the same expression
  string in the tab.
- Input, screenshot and dialog CDP calls become in-page DOM work
  (`Input.dispatchMouseEvent` and friends become `MouseEvent`/`KeyboardEvent`
  dispatch; `Page.captureScreenshot` becomes a visible-tab capture).
- Watch events come from `webRequest` and a MAIN-world console patch instead of
  `chrome.debugger.onEvent`.

The extension's only user interface is the same `sidepanel.html`, mounted by Firefox
as a **sidebar** (`sidebar_action`). The toolbar `action` is kept.

See `.ogcode/specs/firefox-port.md` for the full CDP to Firefox mapping, and
`browser-extension/firefox-driver.js` for the implementation.

### What the build does

`sh .ogcode/scripts/build-firefox.sh` (also `make extension-firefox`):

1. Reads `version` from `browser-extension/manifest.json`.
2. Copies the shared files into a staging directory: `background.js`,
   `sidepanel.html`, `sidepanel.js`, `sidepanel.css`, `icons/*`, `README.md`,
   `PROTOCOL.md`, plus every `firefox-*.js` present at build time (test harnesses
   excluded).
3. Generates `manifest.json` from the Chrome one with node. It is derived, never
   hand-maintained: MV3, the same name/version/description/icons, a gecko id,
   Firefox permissions, a background `scripts` list instead of a service worker, a
   `sidebar_action`, an explicit `content_security_policy.extension_pages`
   allowing loopback `connect-src` (Firefox MV3 defaults it to `'self'`, which
   silently kills the `ws://127.0.0.1` hub socket before TCP: the panel then
   sits at "Hub unreachable" while the hub shows no attempt at all), and no
   `side_panel` or `minimum_chrome_version` key.
4. Zips the staging directory's contents with `zip -X`, so `manifest.json` sits at
   the zip root, and prints the archive listing.

Output name: `ogweb-firefox-<version>.zip` in the repository root.

The build warns, and does not fail, when `firefox-driver.js` is missing. That keeps
the package buildable while the drive layer is still in progress, but a package built
that way cannot drive pages.

The generated description swaps the Chrome listing's "Chrome tabs" for "Firefox
tabs"; every other field is copied from `browser-extension/manifest.json`, the single
source of truth for name, version and icons.

### Lint before upload

```sh
unzip -q ogweb-firefox-<version>.zip -d /tmp/ogweb-ff
cd /tmp/ogweb-ff && npx --yes web-ext@8 lint --source-dir .
```

`web-ext lint` currently reports **0 errors** and these warnings, all expected:
`UNSUPPORTED_API` for `chrome.debugger.*` and `chrome.sidePanel.*` (dead branches in
`background.js`, guarded so the file loads where those APIs are absent), and one
`DANGEROUS_EVAL` for the `eval` inside `firefox-driver.js` that carries the page
expressions `background.js` already builds. AMO shows both to the reviewer, so
expect the review to take longer than a trivial add-on's; the review notes below say
what each is for.

The package also loads in a real Firefox as a temporary add-on:
`npx --yes web-ext@8 run --source-dir /tmp/ogweb-ff --firefox=/Applications/Firefox.app/Contents/MacOS/firefox --no-reload`
prints `Installed ... as a temporary add-on`.

## Local install and test

1. Build the package:

   ```sh
   sh .ogcode/scripts/build-firefox.sh
   # or
   make extension-firefox
   ```

2. Install the native messaging host, which is how the extension learns the local
   hub's port and key:

   ```sh
   ogcode native-host install
   ```

   Firefox reads native messaging manifests from a different directory than Chrome:

   - macOS: `~/Library/Application Support/Mozilla/NativeMessagingHosts/com.ogcode.json`
   - Linux: `~/.mozilla/native-messaging-hosts/com.ogcode.json`

   The manifest must allowlist the gecko id `ogweb@ogcode.in` in
   `allowed_extensions` (Chrome uses `allowed_origins` with an extension id). After
   the manifest changes, restart Firefox; it reads native messaging manifests at
   startup.

   Registration only writes into a browser directory that already exists, the same
   rule Chrome follows: launch Firefox once before `ogcode native-host install` on a
   machine that has never run it, or the `Mozilla` folder is absent and nothing is
   written. `ogcode native-host install` prints the paths it wrote, and
   `~/Library/Application Support/Mozilla/NativeMessagingHosts/com.ogcode.json` must
   appear in that list.

3. Unpack the built zip somewhere permanent, then load the extension from that
   folder: open `about:debugging#/runtime/this-firefox`, click **Load Temporary
   Add-on**, and pick its `manifest.json`. `about:debugging` loads a directory, not
   a zip, and the build's staging directory is removed when it finishes.

   ```sh
   mkdir -p /tmp/ogweb-ff && unzip -o ogweb-firefox-<version>.zip -d /tmp/ogweb-ff
   ```

4. Start `ogcode` in a project directory so the hub comes up, open the ogweb sidebar,
   and tick **allow** on a tab in that project's card. Run navigate, snapshot, click
   and screenshot from the agent.

Step 2 needs an ogcode build that knows Firefox's launch shape: Firefox runs the
host as `<exe> <manifest path> ogweb@ogcode.in`, not Chrome's `<exe> chrome-extension://<id>/`,
so a binary built before 2026-12-09 writes only the Chrome manifest and then exits
"unknown command" when Firefox launches it. Rebuild and reinstall before registering
(`make build-server`, then the `install` target's replace + `codesign` step).

The hub only accepts loopback peers, and it must allow the `moz-extension://` origin
alongside `chrome-extension://`. If the sidebar says the hub is unavailable, check
`ogcode hub status` and the hub gate before suspecting the extension.

A hub process started before a rebuild keeps running the OLD origin allowlist, and the
health probe still answers, so the native host never replaces it: the sidebar's
`moz-extension://` handshake gets 403 and the panel says "Hub unreachable". Stop the
stale hub (`ogcode hub stop`) and let the host spawn the current binary; check with
`curl -H 'Origin: moz-extension://x' -H 'Authorization: Bearer <key>' -H 'Connection: Upgrade' -H 'Upgrade: websocket'
-H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
"http://127.0.0.1:7800/api/hub"` (the extension itself sends the key as the `ogcode-key-<key>` subprotocol; a query `?key=` is refused with 401): 101 means the gate is right, 403 means the
running hub predates the fix.

## Parity gaps with the Chrome build

These are real behavioural differences, not bugs to report. Each is stated in the
driver's results where a tool asks for the capability.

| Area | Firefox build behaviour |
|---|---|
| Page evaluation (`evaluate`) | Runs in an **isolated content-script world**. The DOM is readable and writable, page JavaScript globals and framework objects are not. Expressions that depended on `window.jQuery`, app internals or event listeners installed by the page will not see them. |
| Synthetic input | Dispatched as DOM `MouseEvent` and `KeyboardEvent` objects, so `event.isTrusted` is `false`. Most sites respond; sites that explicitly reject untrusted events, or widgets that require browser-native input (some file pickers, IME flows, hardened payment and auth widgets) may not. |
| File upload | **Works via the native host.** There is no Firefox equivalent of `DOM.setFileInputFiles`, so the driver fetches the files' bytes from the native host (`{type:"filedata"}` → base64 payloads) and assigns them in-page through a `DataTransfer`, dispatching bubbling `input` + `change`. Without host bytes upload is refused with `upload needs file bytes from the native host ({type:filedata}): ...`. Limits: 1..10 files, each ≤ 8 MiB (host-enforced). |
| Downloads | **Works, minus Chrome's extras.** The `download` op uses Firefox's `chrome.downloads` API (the generated manifest requests `downloads` only, no `downloads.ui`). Firefox has no `onDeterminingFilename` interceptor and no `setUiOptions`, so page-initiated downloads keep the browser's own save behaviour and its UI stays visible; the op's `notes` say so. There is no `acceptDanger` either: a dangerous download is reported, never auto-accepted. |
| Network bodies | **Unavailable.** `webRequest` carries request and response metadata (URL, method, status, headers it may read), not response bodies. Body capture ops are rejected; the network ring still shows method, URL, status and timing. |
| Screenshots | **Viewport only.** Firefox has no full-page capture through this API. A capture briefly activates the tab (`tabs.update`), captures the visible area, then restores the previously active tab. Background tabs therefore flash to the front for a moment. |
| Dialogs | **Auto-answered only in documents where the page scripts are injected.** The scripts are registered once capture is enabled in the panel (and injected into the current document at that point); with capture off they are unregistered, so new documents load unpatched; a document already injected keeps the patch until it navigates or reloads. Where injected (MAIN world, at document start): `alert` gets OK, `confirm` gets false (dismissed), `prompt` gets null (no value can be prompted: nothing can type into a native prompt). The driver records what was shown, so the panel can report it. Accepting a `confirm` or supplying a `prompt` value is **not supported**, and a dismissed dialog cannot be re-opened later. |
| Debugger banner | **None.** Chrome shows its "started debugging this browser" banner; Firefox has no such banner for this design. |
| Device emulation | Not available. Ops that ask for a metrics override resolve without effect, and snapshots report `emulated:false`. |
| Permissions | Firefox cannot attach a debugger, so it does not request `debugger`. It requests `scripting` and `<all_urls>` instead, which Chrome does not need. |

## Permission justifications (AMO reviewer fields)

**tabs**: The sidebar lists the open tabs so the user can grant or revoke access per
tab by URL and title. Tab identities are also required to refuse operations that
reference a tab id that no longer exists, so a recycled tab can never be acted on.

**storage**: Persists three small values locally: the local hub's address and key
(learned from the ogcode app), the per-project per-tab allowlist, and capture
settings. Nothing else is stored and nothing is synced.

**nativeMessaging**: Lets the extension talk to our own locally installed native
messaging host (`com.ogcode`, registered by `ogcode native-host install`) to receive
the local hub's loopback port and key without copy-paste. The exchange happens only
with that one host on the user's own machine and carries no page data.

**alarms**: A one-minute repeating alarm revives the hub connection after the
background context is suspended, so the extension reconnects on its own instead of
waiting for the user to reopen the sidebar. The alarm carries no data and does no work
when the socket is already up.

**scripting**: The Firefox build has no debugger API, so page snapshots, DOM reads,
clicks, key presses and text insertion are executed as injected scripts
(`chrome.scripting.executeScript`) in tabs the user has explicitly allowed. Every
injection first re-checks the per-project allowlist and refuses any tab the user has
not ticked.

**webRequest**: The Firefox build has no `chrome.debugger.onEvent`, so request and
response metadata for allowed tabs is observed with `webRequest` listeners. This
feeds the same network ring the Chrome build fills from CDP. Only metadata is read;
response bodies are not available and are not requested.

**Host permissions (`<all_urls>`)**: The Chrome build requests no host permissions
because all page access goes through `chrome.debugger`, which is not origin-scoped.
Firefox has no debugger API, so `chrome.scripting.executeScript` and
`chrome.tabs.captureVisibleTab` both need host access to the page. `<all_urls>` is
requested because the user may allow any tab on any site, and the permission cannot
be narrowed to a fixed list in advance. Access is still gated per operation by the
user's per-tab allowlist, and the extension performs no cross-origin network
requests of its own; its WebSocket dials only the loopback hub.

## AMO listing fields

Public copy: keep the no-em-dash rule, the same as `STORE_LISTING.md`.

| field | value |
|---|---|
| Name | ogweb |
| Short description | Drive your Firefox tabs from ogcode through the local ogcode hub, limited to tabs you explicitly allow. |
| Category | Developer Tools |
| Tags | None usable: AMO only offers its fixed tag list (ad blocker, dark mode, privacy, ...), none of which fits ogweb, so leave Tags empty rather than picking a wrong one |
| Language | English |
| License | (match the repository license) |
| Homepage | https://ogcode.in (Additional Details > Homepage; set 2026-12-09) |
| Developer Comments | The "Review notes" text below (Technical Details > Developer Comments; set 2026-12-09) |
| Contributions URL | Leave empty: AMO only accepts a funding URL here (`URL path for GitHub Sponsors must contain /sponsors/.`), not a repository URL |
| Privacy policy | https://ogcode.in/docs/privacy/ |
| Icon | `amo-listing/ogweb-icon-128.png`, resized from `docs/media/logo.png` (the same source as `browser-extension/icons/icon128.png`) |
| Screenshots | Firefox-worded 1280x800 pair in `amo-listing/` (`ogweb-firefox-hero-1280x800.png`, `ogweb-firefox-projects-1280x800.png`), rendered from the real panel by `sh .ogcode/scripts/amo-shots/shoot.sh`. The Chrome screenshots in `cws-listing/` say "Chrome" and must not be uploaded here. |

Detailed description (same body as the Chrome listing, adjusted for the sidebar and
Firefox):

> ogweb connects ogcode running on your own machine to your real Firefox tabs, so an
> agent can see a page the way you see it: logged in, cookies included, no separate
> automation browser. One local hub multiplexes every ogcode project on the machine
> behind a single socket. Nothing happens without you: expand a project's card in the
> sidebar and tick **allow** on each tab that project may share. The allowlist is
> checked again on every single operation, per project, so unticking a tab locks that
> agent out immediately.
>
> When the agent works on a granted tab, the sidebar always shows the live connection
> state, one card per project and the current allowlist. Unlike the Chrome build,
> Firefox shows no debugger banner; the sidebar is the place to confirm what is being
> shared. The extension talks to exactly one destination, the ogcode hub on this
> computer, and never sends anything anywhere else: the hub accepts only loopback
> peers and the extension's own origin. No analytics, no accounts, nothing stored
> beyond the hub coordinates, the per-tab allowlist and a few capture settings.
>
> Requires ogcode running locally. Start it once (it brings the hub up), open the
> sidebar from the toolbar icon, and grant the tabs to share in each project's card.

Single purpose: Bridge the local ogcode hub to Firefox tabs the user has explicitly
allowed, so the agent of each local project can view and drive only its own granted
tabs.

### AMO data collection (consent form)

AMO asks whether the extension collects or transmits each category of data. Answers
for this build, taken from the data-use section of `STORE_LISTING.md`:

| category | answer |
|---|---|
| Website content | **Yes.** Page snapshots, page content and screenshots, only from tabs the user has granted and only while the grant stays ticked. |
| Authentication information | **No.** The extension does not read, store or transmit credentials, cookies or tokens. It does not fill or scrape login forms; it drives the page the user is already logged into, and the browser keeps the session. |
| Personal communications, location, health, financial, browsing history, activity, search terms | **No.** |
| Sold or shared with third parties | **No.** |
| Used for advertising, profiling or credit | **No.** |
| Off-device transmission | Only over the WebSocket to the ogcode hub on the user's own computer. Never to the publisher or any third party. |

If AMO's form treats "viewing page content of a logged-in tab" as authentication
information, answer yes for that category and reuse the website-content explanation;
the underlying fact is unchanged, no credential is collected and nothing leaves the
machine.

## Review notes (AMO "Notes for reviewers")

> ogweb is the companion extension of ogcode, a locally-run coding agent. To
> reproduce: run the ogcode binary in a project directory (it serves on a localhost
> port and brings up the ogcode hub on 127.0.0.1:7800), run `ogcode native-host
> install` so the Firefox native host manifest is written, open the ogweb sidebar
> from the toolbar, and tick **allow** on a tab in that project's card. The extension
> gets the hub's port and key from the native messaging host; there is no token to
> paste. The agent can then run snapshot, click, type and screenshot ops on that tab.
>
> The gecko id is `ogweb@ogcode.in`, and the native host manifest allowlists exactly
> that id. Everything is local: the WebSocket dials only the loopback hub, ops only
> act on tabs allowlisted for the project that sent them, and the allowlist is
> re-checked per operation. One project's grant never authorizes another project.
> There are no remote requests and no analytics. The Firefox build has no debugger
> API, so it uses `scripting` with host permissions to run page expressions on
> granted tabs only; it also has no debugger banner, which is why the sidebar shows
> the live share state.
>
> A demo video is available on request.

## Signing and submission

1. Create an AMO account at https://addons.mozilla.org/developers/ (a Firefox Account
   is enough; there is no developer registration fee).
2. Bump `version` in `browser-extension/manifest.json`, then run
   `make extension-firefox`. The zip is `ogweb-firefox-<version>.zip`.
3. Submit at https://addons.mozilla.org/developers/addon/submit/ and choose the
   distribution:
   - **Listed on AMO**: public in AMO search and installable from the site. Needs the
     listing fields, category, tags, data consent answers and review notes above.
   - **Unlisted (self-distribution)**: no public listing; you get a signed `.xpi` you
     host yourself and users install from your site.
4. Upload the zip, fill in the fields above, and submit for review. `scripting` plus
   `<all_urls>` is a broad-permission combination that draws manual review; if the
   review stalls, reply with the review notes text and the demo video.
5. After approval, the listed version goes live. Every later update reuses this file
   plus a version bump and a fresh upload.

### Self-hosted signing alternative

Without an AMO listing, sign the same zip with Mozilla's signing service:

```sh
npx web-ext sign \
  --source-dir browser-extension/.firefox-build \
  --artifacts-dir dist \
  --channel=unlisted \
  --api-key "$AMO_JWT_ISSUER" \
  --api-secret "$AMO_JWT_SECRET"
```

The API key and secret come from https://addons.mozilla.org/developers/addon/api/key/.
The command needs the staging directory, so run the build first and copy the staging
directory aside, or build into a kept directory. Signed packages are `.xpi` files;
renaming one to `.zip` is fine for inspection but Firefox installs it as `.xpi`.
Signed unlisted builds are what Firefox accepts for permanent installation;
temporary add-ons loaded from `about:debugging` do not need signing.

### Version bump rule

`browser-extension/manifest.json` is the only place the version lives. Change it
there, then rebuild: `make extension-firefox`. Never edit a generated manifest by
hand, and never upload a version AMO has already seen. Firefox and Chrome builds share
the version number.

### Rollback

AMO keeps every uploaded version, but a version that has been made public cannot be
withdrawn from users who installed it. To recover, ship the next patch: check out the
previous tag's `browser-extension` directory on a clean worktree
(`git checkout <prev-tag> -- browser-extension`), bump `version` in `manifest.json` to
the next patch, run `make extension-firefox`, and submit that. Say in the listing's
release notes that the update only restores the earlier behaviour.
