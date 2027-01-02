import { describe, expect, test } from "bun:test";
import { StreamerState } from "./streamer-state";

const aliceDoc = JSON.stringify({
  schema: 1,
  platform: "tiktok",
  username: "alice",
  status: "live",
  added_at: 1690000000,
  last_live_start: 1700000000,
  monitor: true,
  record: true,
  variant: "720p",
  activity: "recording",
  active_session_id: "sess1",
});

const aliceStats = JSON.stringify({
  total_bytes: 1024,
  duration_ns: 2_500_000_000,
  speed_bps: 512,
  session_id: "sess1",
});

describe("StreamerState.snapshot", () => {
  test("reads tags.state as Tags, never as a Streamer row", () => {
    const s = new StreamerState();
    expect(s.snapshot().tags).toBeNull();
    s.applyKvEntry("streamer.tiktok.alice.state", "PUT", aliceDoc);
    s.applyKvEntry(
      "tags.state",
      "PUT",
      JSON.stringify({
        tags: [
          { name: "FPS", color: "blue", streamers: [{ platform: "tiktok", username: "alice" }] },
          { name: "Empty", streamers: [] },
        ],
      }),
    );
    const snap = s.snapshot();
    expect(snap.streamers.map((v) => v.username)).toEqual(["alice"]);
    expect(snap.tags).toEqual([
      { name: "FPS", color: "blue", streamers: [{ platform: "tiktok", username: "alice" }] },
      { name: "Empty", color: undefined, streamers: [] },
    ]);
  });

  test("a malformed tags.state reads as no Tags", () => {
    const s = new StreamerState();
    s.applyKvEntry("tags.state", "PUT", "{not json");
    expect(s.snapshot().tags).toEqual([]);
  });

  test("reads a login the platform refuses apart from an expired one", () => {
    const s = new StreamerState();
    s.applyKvEntry(
      "platformlogin.bigo.state",
      "PUT",
      JSON.stringify({ platform: "bigo", healthy: false, refused: true, captured_at: 1 }),
    );
    // A daemon that predates refusals sends no field: an expired login.
    s.applyKvEntry(
      "platformlogin.twitch.state",
      "PUT",
      JSON.stringify({ platform: "twitch", healthy: false, captured_at: 1 }),
    );
    const byPlatform = new Map(s.snapshot().accounts.map((a) => [a.platform, a]));
    expect(byPlatform.get("bigo")).toMatchObject({ healthy: false, refused: true });
    expect(byPlatform.get("twitch")).toMatchObject({ healthy: false, refused: false });
  });

  test("maps docs to views and attaches stats via active_session_id", () => {
    const s = new StreamerState();
    s.applyKvEntry("streamer.tiktok.alice.state", "PUT", aliceDoc);
    s.applyKvEntry(
      "streamer.tiktok.alice.session.sess1.stats",
      "PUT",
      aliceStats,
    );
    // A foreign session's stats and non-doc keys must not leak in.
    s.applyKvEntry("streamer.tiktok.alice.session.old.stats", "PUT", aliceStats);
    s.applyKvEntry("streamer.tiktok.alice.monitor", "PUT", "false");

    const snap = s.snapshot();
    expect(snap.streamers).toHaveLength(1);
    const v = snap.streamers[0]!;
    expect(v.username).toBe("alice");
    expect(v.liveStatus).toBe("live");
    expect(v.activity).toBe("recording");
    expect(v.variant).toBe("720p");
    expect(v.addedAt).toBe(1690000000);
    expect(v.lastLiveStart).toBe(1700000000);
    expect(v.stats).toEqual({ totalBytes: 1024, durationMs: 2500, speed: 512 });
  });

  test("row exists iff its doc exists", () => {
    const s = new StreamerState();
    // Residual session keys alone must not synthesize a row.
    s.applyKvEntry("streamer.tiktok.bob.session.s9.stats", "PUT", aliceStats);
    expect(s.snapshot().streamers).toHaveLength(0);

    s.applyKvEntry("streamer.url.abc123.state", "PUT", aliceDoc);
    expect(s.snapshot().streamers).toHaveLength(1);

    s.applyKvEntry("streamer.url.abc123.state", "DEL");
    expect(s.snapshot().streamers).toHaveLength(0);
  });

  test("collects daemon meta", () => {
    const s = new StreamerState();
    s.applyKvEntry("daemon.version", "PUT", "1.2.3");
    s.applyKvEntry("daemon.subscription_count", "PUT", "4");
    const snap = s.snapshot();
    expect(snap.daemon.version).toBe("1.2.3");
    expect(snap.daemon.subscriptionCount).toBe(4);
  });

  test("reads the account link", () => {
    const s = new StreamerState();
    expect(s.snapshot().daemon.cloudLinkStatus).toBeNull();

    s.applyKvEntry("daemon.cloud_account", "PUT", JSON.stringify({ linked: true, email: "a@example.com" }));
    expect(s.snapshot().daemon.cloudLinkStatus).toEqual({ linked: true, email: "a@example.com" });

    s.applyKvEntry("daemon.cloud_account", "PUT", JSON.stringify({ linked: false }));
    expect(s.snapshot().daemon.cloudLinkStatus).toEqual({ linked: false });

    // A malformed value keeps nothing rather than a half-read account.
    const t = new StreamerState();
    t.applyKvEntry("daemon.cloud_account", "PUT", "{");
    expect(t.snapshot().daemon.cloudLinkStatus).toBeNull();
  });

  test("reads a block from the upstream version", () => {
    const s = new StreamerState();
    expect(s.snapshot().daemon.blocked).toBe(false);

    s.applyKvEntry("daemon.upstream_version", "PUT",
      JSON.stringify({ blocked: true, blocked_until: 1700000000 }));
    expect(s.snapshot().daemon.blocked).toBe(true);
    expect(s.snapshot().daemon.blockedUntil).toBe(1700000000);

    s.applyKvEntry("daemon.upstream_version", "PUT", JSON.stringify({ blocked: true }));
    expect(s.snapshot().daemon.blockedUntil).toBeNull();

    s.applyKvEntry("daemon.upstream_version", "PUT", JSON.stringify({ recommended_version: "1.0.0" }));
    expect(s.snapshot().daemon.blocked).toBe(false);
  });

  test("maps split fields from the doc", () => {
    const s = new StreamerState();
    const doc = JSON.stringify({
      schema: 1,
      platform: "tiktok",
      username: "carol",
      status: "offline",
      monitor: true,
      record: true,
      split_size: "2GB",
      split_duration: "1h30m",
    });
    s.applyKvEntry("streamer.tiktok.carol.state", "PUT", doc);
    const v = s.snapshot().streamers[0]!;
    expect(v.splitSize).toBe("2GB");
    expect(v.splitDuration).toBe("1h30m");
  });

  test("absent split fields default to empty string", () => {
    const s = new StreamerState();
    // aliceDoc carries no split_size / split_duration keys.
    s.applyKvEntry("streamer.tiktok.alice.state", "PUT", aliceDoc);
    const v = s.snapshot().streamers[0]!;
    expect(v.splitSize).toBe("");
    expect(v.splitDuration).toBe("");
  });

  test("maps avatar_url to avatarUrl", () => {
    const s = new StreamerState();
    const doc = JSON.stringify({
      schema: 1,
      platform: "twitch",
      username: "dave",
      status: "offline",
      monitor: true,
      record: true,
      avatar_url: "https://img.recordthis.live/streamer-avatars/twitch/x.jpg",
    });
    s.applyKvEntry("streamer.twitch.dave.state", "PUT", doc);
    const v = s.snapshot().streamers[0]!;
    expect(v.avatarUrl).toBe(
      "https://img.recordthis.live/streamer-avatars/twitch/x.jpg",
    );
  });

  test("absent avatar_url leaves avatarUrl undefined", () => {
    const s = new StreamerState();
    // aliceDoc carries no avatar_url key.
    s.applyKvEntry("streamer.tiktok.alice.state", "PUT", aliceDoc);
    const v = s.snapshot().streamers[0]!;
    expect(v.avatarUrl).toBeUndefined();
  });
});

describe("StreamerState download queue", () => {
  test("reads the queue's rev, count and every running Download's progress", () => {
    const s = new StreamerState();
    expect(s.snapshot().downloads).toEqual({ queueRev: null, pending: 0, progress: [] });
    s.applyKvEntry("download.queue_rev", "PUT", "7");
    s.applyKvEntry("download.pending", "PUT", "3");
    s.applyKvEntry(
      "download.progress",
      "PUT",
      JSON.stringify([
        { id: 1, stage: "download", have: 10, size: 100, speed: 5, sources: 2 },
        { stage: "verify" },
      ]),
    );
    const d = s.snapshot().downloads;
    expect(d.queueRev).toBe("7");
    expect(d.pending).toBe(3);
    expect(d.progress).toEqual([{ id: 1, stage: "download", have: 10, size: 100, speed: 5, sources: 2 }]);
    s.applyKvEntry("download.progress", "PUT", "not json");
    expect(s.snapshot().downloads.progress).toEqual([]);
  });
});
