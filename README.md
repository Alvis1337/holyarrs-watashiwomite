# Watashiwomite for HolyArrs

Keeps HolyArrs in step with MyAnimeList, the way the [Watashiwomite app](https://github.com/Alvis1337/Watashiwomite) kept Sonarr in step:

- **Your list goes straight into the Library.** Every anime on the MAL lists you pick is matched and added, season by season: "Attack on Titan Season 3" on MAL keeps just season 3 up to date.
- **Family lists become requests.** Anyone who links their MAL user name gets their anime asked for as them, so their weekly limits and your approval apply.
- **It cleans up after itself.** Anime that leave the lists you sync (removed on MAL, dropped, or a list you unticked) are taken back out, with their downloads cancelled. Only titles Watashiwomite added, Completed ones kept by default, files kept unless you say otherwise.
- **Exact matching.** Entries are matched by their MAL id through the community [anime-lists](https://github.com/Fribb/anime-lists) mapping (MAL → TVDB/TMDB, per season). Anything it doesn't cover falls back to HolyArrs' own lookup with fuzzy names, and **Fix match** pins any entry by hand.
- **A dashboard page** inside HolyArrs: the four stats, filters and search, every entry with its poster and progress, sync preview, history, removal candidates, Library actions and your MAL status, score and episodes, saved back to MAL.
- **Around HolyArrs:** a Home card, a MyAnimeList section on title pages, the MAL score among a title's ratings, and an Alert when a sync adds anime.

## Setting up

1. On [myanimelist.net/apiconfig](https://myanimelist.net/apiconfig) choose **Create ID**.
   - **App Type:** `other` (no secret) or `web` (gives a Client Secret).
   - **App Redirect URL:** anything you like, such as `http://localhost/`. The address doesn't need to load.
2. Install Watashiwomite from HolyArrs' **Plugins** page and approve what it asks for.
3. In its settings, fill in:
   - **MAL Client ID** (and **MAL Client Secret** for a web app).
   - **MAL App Redirect URL**, set to exactly the Redirect URL you saved at MAL.
   - **Sync every (hours)**.
4. Open **Watashiwomite** in the sidebar, then **Settings → MyAnimeList account → Start sign-in**:
   1. Copy the address into a new tab and allow access.
   2. Paste the address MAL sends you to.
   3. Choose **Finish sign-in**.
5. Pick your lists on the **Sync** tab, press **Preview**, then **Sync now**.

### Linking family members

On the **Family** tab:
1. Type the person's MAL user name and choose **Make code**. Their MAL list has to be public.
2. They enter the code in HolyArrs under **My account → Linked plugins**.

From the next sync on, their missing anime are requested as them, and each anime is asked for only once.

## What it can touch

| Permission | Used for |
|---|---|
| `library.read`, `library.change` | Reading the Library; adding shows and movies; turning seasons on; Search missing; Refresh metadata |
| `library.delete` | Taking out titles this plugin added once they leave your lists (can be turned off), and **Remove from the Library** |
| `downloads.read`, `downloads.delete` | Cancelling the downloads of a title it takes out; HolyArrs leaves them running otherwise |
| `files.folders.read`, `downloads.rules.read` | The Library folder and Pick rules choices in Settings |
| `requests.read`, `requests.change`, `requests.users.read` | Requests for linked family members, as them; the link codes |
| `pages.add`, `pages.home-widget`, `pages.title-section` | The dashboard page, the Home card and the title page section |
| `sources.metadata` | The MAL score among a title's ratings |
| `alerts.webhooks.send` | One Alert when a sync adds anime (can be turned off) |

| Host | Why |
|---|---|
| `myanimelist.net` | The MAL sign-in |
| `api.myanimelist.net` | Lists, scores, and status changes you save |
| `cdn.myanimelist.net` | Posters, shown on the page |
| `raw.githubusercontent.com` | The anime-lists mapping, read weekly |

What it keeps:
- Everything lives in its data folder.
- Your MAL sign-in is stored there and sent only to MyAnimeList.
- It sends nothing anywhere else: no telemetry and no other hosts.

## How the page works

HolyArrs shows plugin pages in a sandboxed frame that may only load its own files. So:
- The page reads its data as a script, `state/<n>.js`.
- It sends commands by loading `cmd/<key>/<n>/<command>/<args>.js`, and the answer calls back into the page.
- The key is new on every start and written only into the page, which HolyArrs hands only to the owner.
- Long jobs, such as syncs and batches, run in the background, and the page follows their progress.

## Developing

```sh
go vet ./... && go test -race ./...
mkdir -p /tmp/plugin-data && HOLYARRS_PLUGIN_DATA=/tmp/plugin-data go run .   # Ctrl+C stops it cleanly
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -mod=readonly -o build/amd64/plugin .
```

To run a build in your own HolyArrs:
1. Turn on developer mode on the Plugins page.
2. Copy `holyarrs-plugin.json` and the built `plugin` to `<config>/plugins/_dev/watashiwomite/`.
3. Select **Install from folder**, or **Reload** after a new build.

No dependencies outside Go's standard library.

## Licence

Unlicense, like the app.
