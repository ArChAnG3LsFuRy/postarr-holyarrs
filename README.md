# Postarr for HolyArrs

Better posters and backgrounds for your movies and shows, with quality and rating badges, kept up to date in [HolyArrs](https://github.com/HolyArrs/HolyArrs), Plex, Emby and Jellyfin.

This is the HolyArrs plugin version of [Postarr](https://github.com/ArChAnG3LsFuRy/postarr).

![Movies in HolyArrs with Postarr's posters and quality badges](docs/screenshots/library.jpg)

## What it does

- **Pick by hand.** Open the Postarr page, or choose **Choose poster** in a movie's or show's More menu (HolyArrs 1.4.0 and newer). The choices come from TMDB, plus FanArt.tv and TheTVDB when you add their keys. Posters without words can be listed first, and season posters can be picked too.
- **Badges.** Resolution, HDR, audio, IMDb, Rotten Tomatoes, Metacritic and other scores, content rating, edition, languages, awards, the IMDb Top 250 and more. You choose which badges show and where they go.
- **Automatic mode.** Checks the library on a schedule and whenever HolyArrs changes a title. It picks a poster for titles you haven't picked yourself, redraws badges when a file or rating changes, and puts your poster back if HolyArrs replaces it. The Automatic page shows what it is doing as it goes.
- **Media servers.** Posters and season posters can also go to Plex, and posters, backgrounds and season posters to Emby and Jellyfin.
- **A poster for each version (Plex only).** When a movie or show is in more than one Plex library (an HD and a 4K one, say), every version gets the poster with badges for its own file, and you can give any one version a poster of its own: pick its library under **Plex version** on the poster page. HolyArrs, Emby and Jellyfin keep one poster for all versions.
- **Collections.** Collection posters, and automatic collections from MDBList and Trakt lists, made in Plex.
- **Import.** Bring in posters, badge settings and collections from a Postarr app backup.

## Screenshots

**Choose a poster.** Every choice for a title, with where it comes from and its size. For a title in more than one Plex library, **Plex version** gives one version a poster of its own.

![Choosing a poster for Avengers: Endgame](docs/screenshots/choose-poster.jpg)

**Badges.** Turn badges on, then drag them where you want them on the poster.

![The Badges page](docs/screenshots/badges.jpg)

**Automatic mode.** What Postarr is doing right now, and which media servers are connected.

![The Automatic page](docs/screenshots/automatic.jpg)

**Every title in one place.** Open any movie or show to pick its poster or background.

![Postarr's list of titles](docs/screenshots/titles.jpg)

## Install and set up

### 1. Install

In HolyArrs, open **System > Add-ons**, **Plugins** tab. Select **Install** next to **Postarr** and approve what it asks for.

### 2. Add your TMDB key

Postarr needs one key, from TMDB. It is free.

1. Make an account at [themoviedb.org](https://www.themoviedb.org/signup), then open [Settings, API](https://www.themoviedb.org/settings/api) and ask for a key.
2. In **System > Add-ons**, open **Postarr**, select **Settings** and paste it into **TMDB API key**. The short "API Key" and the long "API Read Access Token" both work.

Set **Poster language** to a two-letter code, like `en`, to list posters in that language first.

### 3. Add other keys (optional)

Each one adds more. Leave out any you don't want.

| Setting | What it adds | Where to get it |
|---|---|---|
| **FanArt.tv API key** | More posters, backgrounds and season posters | [fanart.tv/get-an-api-key](https://fanart.tv/get-an-api-key/) |
| **TheTVDB API key** | More show and season posters | [thetvdb.com/api-information](https://thetvdb.com/api-information) |
| **OMDb API key** | The Oscar and Emmy badges | [omdbapi.com/apikey.aspx](https://www.omdbapi.com/apikey.aspx) (the free one is enough; the key comes by email) |
| **MDBList API key** | The IMDb Top 250 badge, collections and MDBList lists | [mdblist.com/preferences](https://mdblist.com/preferences/), in the API section |
| **Trakt Client ID** | Automatic collections from public Trakt lists | [trakt.tv/oauth/applications](https://trakt.tv/oauth/applications): choose **New Application**, give it any name, put `urn:ietf:wg:oauth:2.0:oob` as the redirect address, and copy the **Client ID** (not the secret) |

### 4. Add Plex, Emby or Jellyfin (optional)

Fill in the address and key for each server you use:

| Server | Address setting | Key setting | Where to find the key |
|---|---|---|---|
| Plex | **Plex address** | **Plex token** | [Plex's guide to finding your token](https://support.plex.tv/articles/204059436-finding-an-authentication-token-x-plex-token/) |
| Emby | **Emby address** | **Emby API key** | In Emby: **Settings**, **Advanced**, **API Keys**, then **New API Key** |
| Jellyfin | **Jellyfin address** | **Jellyfin API key** | In Jellyfin: **Dashboard**, **API Keys**, then **+** |

**Write the address as a name, not as numbers.** HolyArrs refuses addresses like `http://192.168.1.10:32400`. Use the server's name, like `http://plex:32400` when it runs in Docker beside HolyArrs, or `http://host.docker.internal:32400` when it runs on the same computer outside HolyArrs' container.

**On Linux**, `host.docker.internal` only works once HolyArrs' container is told about it. Docker Desktop on Windows and Mac does this by itself. Add this to HolyArrs in its compose file, then recreate the container (with `docker run`, add `--add-host=host.docker.internal:host-gateway` instead):

```yaml
    extra_hosts:
      - "host.docker.internal:host-gateway"
```

**Then let Postarr reach each server.** HolyArrs blocks every address on your own network until you allow it, so this step is needed even when the address and key are right:

1. In HolyArrs, open **System > Add-ons** and open **Postarr**.
2. On the **Choices** tab, under **Your choices**, find **Also allow your own server**.
3. Type the same name and port you put in the address setting, **without** `http://`. For more than one server, put a comma between them.
4. Select **Save**.

What the name is depends on where each server runs, not on which server it is:

| Where the server runs | Address setting | Also allow your own server |
|---|---|---|
| On the same computer as HolyArrs, not in Docker | `http://host.docker.internal:32400` | `host.docker.internal:32400` |
| In Docker, on the same Docker network as HolyArrs | `http://plex:32400` (its container name) | `plex:32400` |

So if Plex, Emby and Jellyfin all run on the same computer, all three start with `host.docker.internal` and differ only in the port, like `host.docker.internal:32400, host.docker.internal:8096, host.docker.internal:8097`. `localhost` never works here: inside HolyArrs' container it means the container itself. Use the port each server really uses: Plex's is usually `32400`, Emby's and Jellyfin's `8096` (if both run on one computer, one of them will have another, such as `8097`).

Save the settings too, and Postarr restarts. On the **Postarr** page, choose **Automatic**: it says which servers are connected, and **Test the media servers and the picture sources** checks each address and key without changing anything.

### 5. Use it

- **Pick a poster:** open the **Postarr** page, or choose **Choose poster** in a movie's or show's **More** menu (HolyArrs 1.4.0 and newer).
- **Badges:** choose which badges show and where on the **Badges** page.
- **Automatic mode:** turn it on to keep the whole library up to date. The **Automatic** page shows what it is doing.

### If something doesn't work

| What you see | What to do |
|---|---|
| "Could not connect to Plex" (or Emby, Jellyfin) now and then on the **Automatic** page | Nothing: the server was busy or restarting, and the next check looks again. If it is there at every check, check that the server is running and that its address in Postarr's settings is right. On HolyArrs 1.4.22 and older it can also mean the next row |
| "HolyArrs did not let Postarr reach Plex" (or Emby, Jellyfin) | Add the server's name and port, without `http://`, under **Also allow your own server** (**System > Add-ons**, **Postarr**, the **Choices** tab; see step 4) |
| "HolyArrs is in offline mode" | Turn offline mode off in HolyArrs |
| "Plex refused", or "Emby refused the call" (or the same for Jellyfin) | Check that the token or key in Postarr's settings belongs to the server's owner or an administrator |
| "Did not answer in time" | The server is running slowly. Try again in a moment, or let the next check do it |
| "Not sent to Plex" (or Emby, Jellyfin) after picking a picture | The message says why: the server is off or didn't answer in time, it didn't take the picture, or it doesn't have the title or season yet. The others still got it. In automatic mode it is sent at a later check, except a background for Plex; otherwise pick it again |
| "Left as it is for now" or "didn't answer" on the **Automatic** page | HolyArrs, Plex or TMDB couldn't say which badges the title should have, so its poster was not redrawn. The next check looks again. If it keeps happening for shows, check that the computer or drive holding your media is on and can be reached |
| A media server address is refused | Write it as a name, not as numbers (see step 4) |
| A show appears once per season in Emby or Jellyfin, and only one of them gets the poster | The TV library points at each show's own folder. Point it at the folder that holds all your show folders, then scan the library again |
| No posters to pick from | Check the **TMDB API key**. **Test the media servers and the picture sources**, on Postarr's **Automatic** page, checks each key |

## What it needs

| | |
|---|---|
| HolyArrs | 1.3.32 or newer (1.4.0 or newer for Choose poster in the More menu) |
| Websites | `api.themoviedb.org`, `image.tmdb.org`; with their keys, `webservice.fanart.tv`, `assets.fanart.tv`, `api4.thetvdb.com`, `artworks.thetvdb.com`, `www.omdbapi.com`, `api.mdblist.com`, `api.trakt.tv` |
| Your own servers | Plex, Emby and Jellyfin, each optional. Add each address under **Also allow your own server**, written as a name (like `http://host.docker.internal:32400`), not as numbers |
| Permissions | read your library and its extras, set artwork, add pages, hear library events |
| Settings | a free TMDB API key; every other key is optional |

It reads no folders. It keeps your choices, badge layout and a small picture cache in its own data folder.

## Support

Questions, problems or ideas: [open an issue](https://github.com/ArChAnG3LsFuRy/postarr-holyarrs/issues), or email postarr.plugin@gmail.com.

## Build

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o plugin .
go test ./...
```

To try a build in HolyArrs, turn on developer mode and copy `plugin` and `holyarrs-plugin.json` into `/config/plugins/_dev/postarr/`, then press Reload.

## Licence

MIT. The badge images and font have their own notices in [THIRD-PARTY-NOTICES.md](THIRD-PARTY-NOTICES.md).
