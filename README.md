# Postarr for HolyArrs

Better posters and backgrounds for your movies and shows, with quality and rating badges, kept up to date in [HolyArrs](https://github.com/HolyArrs/HolyArrs), Plex, Emby and Jellyfin.

This is the HolyArrs plugin version of [Postarr](https://github.com/ArChAnG3LsFuRy/postarr).

## What it does

- **Pick by hand.** Open the Postarr page, or choose **Choose poster** in a movie's or show's More menu (HolyArrs 1.4.0 and newer). The choices come from TMDB, plus FanArt.tv and TheTVDB when you add their keys. Posters without words can be listed first, and season posters can be picked too.
- **Badges.** Resolution, HDR, audio, IMDb, Rotten Tomatoes, Metacritic and other scores, content rating, edition, languages, awards, the IMDb Top 250 and more. You choose which badges show and where they go.
- **Automatic mode.** Checks the library on a schedule and whenever HolyArrs changes a title. It picks a poster for titles you haven't picked yourself, redraws badges when a file or rating changes, and puts your poster back if HolyArrs replaces it. The Automatic page shows what it is doing as it goes.
- **Media servers.** Posters and season posters can also go to Plex, and posters, backgrounds and season posters to Emby and Jellyfin.
- **A poster for each version (Plex only).** When a movie or show is in more than one Plex library (an HD and a 4K one, say), every version gets the poster with badges for its own file, and you can give any one version a poster of its own: pick its library under **Plex version** on the poster page. HolyArrs, Emby and Jellyfin keep one poster for all versions.
- **Collections.** Collection posters, and automatic collections from MDBList and Trakt lists, made in Plex.
- **Import.** Bring in posters, badge settings and collections from a Postarr app backup.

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
