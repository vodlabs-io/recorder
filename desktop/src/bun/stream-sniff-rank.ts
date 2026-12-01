// Ranking for the stream sniffer (stream-sniff.ts): turns what a page's frames
// reported into the candidates the daemon relays, best first. Pure, so it is
// tested against hit lists recorded on real sites.

// A Hit is one report from the in-page sniffer.
export type Hit = {
  // How the URL was seen: fetch, xhr, resource (the page's resource timing),
  // media (a <video>/<source> src set by script), dom (a media element's
  // current source), playing (the source of a media element that is playing),
  // html (an address in the final document), or response (a playlist body the
  // page read: see master/ended).
  kind: string;
  url: string;
  // The document that saw it, which may be an embedded player's frame.
  frame: string;
  // Set on a response hit: whether the playlist lists variants, and whether
  // it has ended (a VOD or a finished broadcast).
  master?: boolean;
  ended?: boolean;
  // Set on a response hit whose body was not a playlist at all.
  invalid?: boolean;
};

export type Candidate = {
  url: string;
  format: "hls" | "flv";
  frame?: string;
};

// AD_HOSTS serve ad creatives, never the content stream. Server-side ad
// insertion (dai.google.com) IS the content stream and is not listed.
const AD_HOSTS = ["imasdk.googleapis.com", "doubleclick.net", "googlesyndication.com"];

export function formatOf(url: string): "hls" | "flv" | null {
  const l = url.toLowerCase();
  if (l.includes(".m3u8") || l.includes("mpegurl")) return "hls";
  if (l.includes(".flv")) return "flv";
  return null;
}

function isAd(host: string): boolean {
  host = host.toLowerCase();
  return AD_HOSTS.some((ad) => host === ad || host.endsWith("." + ad));
}

// namedInPath reports whether a stream URL's path, not just its query, names
// the format. An analytics beacon or an ad call can carry the stream's address
// as a parameter.
function namedInPath(u: URL): boolean {
  const p = u.pathname.toLowerCase();
  return p.includes(".m3u8") || p.includes(".flv") || p.includes("mpegurl");
}

// A path ending in one of these is a file that is never a stream: a tracking
// pixel such as JW Player's ping.gif, a script, a stylesheet or a page.
const NOT_MEDIA = /\.(gif|png|jpe?g|webp|avif|svg|ico|bmp|js|mjs|css|json|xml|html?|woff2?|txt)$/;

type Seen = {
  url: string;
  format: "hls" | "flv";
  frame: string;
  order: number;
  kinds: Set<string>;
  requests: number;
  master: boolean;
  ended: boolean;
  // Whether the page read a playlist body from it.
  read: boolean;
  // Whether the path names the format (see namedInPath).
  inPath: boolean;
};

// collect folds hits into one entry per stream URL.
function collect(hits: Hit[]): Map<string, Seen> {
  const seen = new Map<string, Seen>();
  hits.forEach((h, i) => {
    let u: URL;
    try {
      u = new URL(h.url);
    } catch {
      return;
    }
    if (u.protocol !== "http:" && u.protocol !== "https:") return;
    if (isAd(u.hostname)) return;
    const format = formatOf(h.url);
    if (!format) return;
    const inPath = namedInPath(u);
    if (!inPath && NOT_MEDIA.test(u.pathname.toLowerCase())) return;
    let s = seen.get(h.url);
    if (!s) {
      s = {
        url: h.url,
        format,
        frame: h.frame,
        order: i,
        kinds: new Set(),
        requests: 0,
        master: false,
        ended: false,
        read: false,
        inPath,
      };
      seen.set(h.url, s);
    }
    s.kinds.add(h.kind);
    if (h.kind === "fetch" || h.kind === "xhr" || h.kind === "resource") s.requests++;
    if (h.master) s.master = true;
    if (h.ended || h.invalid) s.ended = true;
    if (h.kind === "response" && !h.invalid) s.read = true;
    // The frame whose player fetched it is the Referer it expects; an html
    // sighting in the top document says less than that.
    if (h.kind !== "html" && h.frame) s.frame = h.frame;
  });
  return seen;
}

// score orders candidates: what a <video> is actually playing first, then a
// playlist the page keeps re-reading (a live media playlist), a master
// playlist (which leaves the quality to choose), anything a player set as its
// source or requested, then an address merely written in the page, and last
// one whose format only a query parameter names (unless its path is a file
// that is never a stream: see NOT_MEDIA).
function score(s: Seen): number {
  let n = s.inPath || s.read ? 0 : -100;
  if (s.kinds.has("playing")) n += 100;
  if (s.requests >= 2) n += 40;
  if (s.master) n += 30;
  if (s.kinds.has("media") || s.kinds.has("dom")) n += 20;
  if (s.kinds.has("fetch") || s.kinds.has("xhr") || s.kinds.has("resource")) n += 10;
  return n;
}

// rank returns the candidates worth relaying, best first. A playlist the page
// read and found ended, or found not to be a playlist, is dropped. A variant of a master that also made the
// list is dropped too, so the daemon gets the master and keeps the choice of
// quality.
export function rank(hits: Hit[], limit = 10): Candidate[] {
  const seen = [...collect(hits).values()].filter((s) => !s.ended);
  seen.sort((a, b) => score(b) - score(a) || a.order - b.order);
  return seen.slice(0, limit).map((s) => ({ url: s.url, format: s.format, frame: s.frame }));
}

// isLiveEnough reports whether hits already hold a stream worth stopping for:
// something playing, a playlist re-read and seen to be one, or an FLV stream
// requested.
export function isLiveEnough(hits: Hit[]): boolean {
  for (const s of collect(hits).values()) {
    if (s.ended) continue;
    if (s.kinds.has("playing") || (s.requests >= 2 && s.read)) return true;
    if (s.format === "flv" && s.inPath && s.requests >= 1) return true;
  }
  return false;
}

// A Frame is an iframe the page's main document holds, with its on-screen area
// in CSS pixels.
export type Frame = { url: string; area: number };

// The smallest iframe taken for a player: a 16:9 frame 320 wide.
const MIN_PLAYER_AREA = 320 * 180;
// Words in an iframe's address that name a player.
const PLAYER_WORDS = /player|embed|live|stream|video|watch|channel|tv/i;

// pickFrame returns the iframe most likely to hold the page's player, or null
// when none looks like one: the largest frame large enough to be a player,
// favouring one whose address names a player. Ad frames and frames already
// opened are skipped.
export function pickFrame(frames: Frame[], opened: ReadonlySet<string>): string | null {
  let best: Frame | null = null;
  let bestScore = 0;
  for (const f of frames) {
    if (opened.has(f.url) || f.area < MIN_PLAYER_AREA) continue;
    let host: string;
    try {
      host = new URL(f.url).hostname;
    } catch {
      continue;
    }
    if (isAd(host)) continue;
    const score = f.area * (PLAYER_WORDS.test(f.url) ? 4 : 1);
    if (score > bestScore) {
      best = f;
      bestScore = score;
    }
  }
  return best?.url ?? null;
}
