#!/usr/bin/env python3
"""Download images from a PUBLIC Google Photos share link.

Works with both forms of share URL:
  - short:  https://photos.app.goo.gl/XXXXXXXX
  - full:   https://photos.google.com/share/<ALBUM_ID>?key=<KEY>
  - single: https://photos.google.com/share/<ALBUM_ID>/photo/<PHOTO_ID>?key=<KEY>

Strategy (no API, no auth, stdlib only):
  1. Follow the share link to the album page HTML.
  2. Read the album's item list from the page's embedded `ds:1` data block: one entry per
     photo with its id and lh3.googleusercontent.com/pw/ base URL, in album order.
     (The HTML itself links only the first ~30 photos; the data block has the rest.)
  3. Append a size suffix to each base URL and download the bytes.

Only works for albums shared by *link* (the URL carries a `key=` token). Albums
shared privately to specific Google accounts return a login wall and cannot be
read this way.

Usage:
  python3 fetch_google_photos.py "<share_url>" [--out DIR] [--width N | --original] [--list]

Examples:
  python3 fetch_google_photos.py "https://photos.app.goo.gl/abc123" --out ./photos --width 2048
  python3 fetch_google_photos.py "<url>" --original          # full-resolution originals
  python3 fetch_google_photos.py "<url>" --list              # print direct image URLs, download nothing
"""

import argparse
import json
import re
import urllib.error
import urllib.request
from pathlib import Path

UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36"
HEADERS = {"User-Agent": UA, "Accept-Language": "en-US,en;q=0.9"}

# An lh3 base URL: https://lh3.googleusercontent.com/pw/<token>   (token may contain - _ and /)
# The size suffix begins at "=" (e.g. =s250-k-no), which is NOT in this class, so the
# match naturally stops at the base.
# Only /pw/ URLs are photos; the page also carries the owner's avatar on another lh3 path.
IMG_BASE_RE = re.compile(r"https://lh3\.googleusercontent\.com/pw/[\w/-]+")
PHOTO_ID_RE = re.compile(r"/photo/([\w-]+)")
SHARE_ID_RE = re.compile(r"/share/([\w-]+)")
KEY_RE = re.compile(r"[?&]key=([\w-]+)")


def fetch(url: str, timeout: int = 30) -> tuple[str, str]:
    """GET a URL (following redirects); return (decoded text, final resolved URL)."""
    req = urllib.request.Request(url, headers=HEADERS)
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return resp.read().decode("utf-8", errors="replace"), resp.geturl()


def fetch_bytes(url: str, timeout: int = 60) -> bytes:
    req = urllib.request.Request(url, headers=HEADERS)
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return resp.read()


def album_items(html: str) -> list[tuple[str, str]]:
    """Return [(photo_id, lh3 base URL)] from the album page's embedded `ds:1` data block.

    The block is `[null, [items...], <continuation token>, <album metadata>, ...]`; each item is
    `[photo_id, [base_url, width, height, ...], timestamp_ms, ...]`.
    """
    start = html.find("key: 'ds:1'")
    if start < 0:
        raise SystemExit("ERROR: album page has no ds:1 data block; Google changed the page format.")
    data, _ = json.JSONDecoder().raw_decode(html, html.index("data:", start) + len("data:"))
    if data[2]:
        # Albums past one page carry a token for a follow-up RPC that this script doesn't implement.
        raise SystemExit(
            f"ERROR: album has more photos than its first page ({len(data[1])}); "
            f"pagination is not implemented, so the download would be incomplete."
        )
    return [(item[0], item[1][0]) for item in data[1]]


def resolve(share_url: str) -> tuple[str, str | None, list[tuple[str, str]]]:
    """Return (final_url, album_id, [(photo_id, lh3 base URL)]) for an album OR single-photo URL."""
    html, final_url = fetch(share_url)
    m = SHARE_ID_RE.search(final_url)
    album_id = m.group(1) if m else None

    single = PHOTO_ID_RE.search(final_url)
    if single:
        m = IMG_BASE_RE.search(html)
        if not m:
            raise SystemExit(f"ERROR: no image URL on photo page {final_url=}")
        return final_url, album_id, [(single.group(1), m.group(0))]
    return final_url, album_id, album_items(html)


def share_link(final_url: str, album_id: str, photo_id: str) -> str:
    """The per-photo Google Photos link a person can open (they can't open photos by number)."""
    m = KEY_RE.search(final_url)
    base = f"https://photos.google.com/share/{album_id}/photo/{photo_id}"
    return f"{base}?key={m.group(1)}" if m else base


def sized(base: str, width: int | None, original: bool) -> str:
    """Append the right size suffix to an lh3 base URL.

    - original=True  -> '=d'      (downloads the original bytes, incl. video)
    - width=N        -> '=wN'     (longest-dimension N, preserves aspect ratio)
    The '-no' guard avoids server-side upscaling / extra processing for stills.
    """
    if original:
        return base + "=d"
    return base + f"=w{width}-no"


def main():
    ap = argparse.ArgumentParser(description="Download images from a public Google Photos share link.")
    ap.add_argument("url", help="Google Photos share link (short or full)")
    ap.add_argument("--out", type=Path, default=Path("photos"), help="output directory")
    ap.add_argument("--width", type=int, default=2048, help="longest-side pixels for viewable JPEGs")
    ap.add_argument(
        "--original", action="store_true", help="download full-resolution originals instead of resized JPEGs"
    )
    ap.add_argument("--list", action="store_true", help="print direct image URLs and exit without downloading")
    args = ap.parse_args()

    final_url, album_id, photos = resolve(args.url)

    if not photos:
        raise SystemExit(
            "ERROR: no photos found. The link may be private, expired, or not a "
            "link-shared album. Confirm it opens in an incognito browser window."
        )

    print(f"Resolved: {final_url}")
    print(f"Album: {album_id}   Photos: {len(photos)}")

    args.out.mkdir(parents=True, exist_ok=True)
    results = []
    digits = max(2, len(str(len(photos))))
    for i, (pid, base) in enumerate(photos, 1):
        img_url = sized(base, args.width, args.original)
        link = share_link(final_url, album_id, pid)
        if args.list:
            print(f"{link}\t{img_url}")
            continue
        ext = "jpg"  # =wN renders JPEG; =d originals keep their type but jpg is a safe default
        dest = args.out / f"photo_{i:0{digits}d}.{ext}"
        try:
            data = fetch_bytes(img_url)
            dest.write_bytes(data)
            results.append(f"{dest.name}\t{link}")
            print(f"  [{i}/{len(photos)}] {pid}: {len(data) // 1024} KB -> {dest}")
        except urllib.error.URLError as e:
            print(f"  [{i}/{len(photos)}] {pid}: download failed ({e})")

    if not args.list:
        (args.out / "links.tsv").write_text("".join(f"{r}\n" for r in results))
        print(f"\nDone. {len(results)} photo(s) in {args.out}/; links.tsv maps each file to its share link.")
        print("View the files (e.g. with the `view` tool). Name photos to people by link, not by number.")


if __name__ == "__main__":
    main()
