# Postarr for HolyArrs

Pick better posters and backgrounds for your movies and shows, right inside [HolyArrs](https://github.com/HolyArrs/HolyArrs).

This is the HolyArrs plugin version of [Postarr](https://github.com/ArChAnG3LsFuRy/postarr). It is an early test version.

## What it does today

- Adds a **Postarr** page to HolyArrs.
- Lists your movies and shows.
- Shows the posters and backgrounds TMDB has for a title.
- Saves the one you pick into HolyArrs as that title's artwork.
- On HolyArrs 1.4.0 or newer, adds **Choose poster** to every movie's and show's More menu, which opens the picker for that title.

## What is coming

- Quality badges on posters (4K, HDR, Dolby Vision, audio, ratings).
- Picking the best poster for the whole library on its own.
- Sending posters, season posters and collection posters to Plex.

## What it needs

| | |
|---|---|
| HolyArrs | 1.3.1 or newer |
| Websites | `api.themoviedb.org`, `image.tmdb.org` |
| Permissions | read your library, set artwork, add a page |
| Setting | a free TMDB API key |

It reads no folders and keeps only a small cache of thumbnails in its own data folder.

## Build

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o plugin .
```

## Licence

MIT
