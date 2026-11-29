# Formats and safety rules

## Layout

```
drive:   /.odraz/archive/photos/<ID>.json        record: the source of truth for the item
         /.odraz/archive/photos/<ID>.jpg         thumbnail, JPEG, long edge at most 512 px
         /.odraz/manifest.json                   sections.archive: {endpoint, bucket, prefix}
target:  /odraz/<drive-key>/<ID>/<file name>     the original, unchanged
         /odraz/<drive-key>/records/<ID>.json    copy of the record
         /odraz/<drive-key>/records/<ID>.jpg     copy of the thumbnail, if it could be stored
```

`<ID>` is a ULID. `<drive-key>` (a-z, 0-9, `-`, at most 64) is chosen by the application and must be the same on
every device for the same drive. `DriveKey` derives it from the server's URL (scheme and host in lower case,
without the default port), the account and the drive.

A target is spelled one way by every application (`NewTargetDescriptor`): `http(s)://host[:port]` in lower case
without the default port (empty for AWS), the bucket, and the prefix without `/` at either end. `CheckTarget` writes,
verifies and purges `/odraz/.check-<ID>` to try the target before it is used.

## Record

`version` (1), `id`, `target` {`endpoint`, `bucket`, `prefix`, `key`}, `sha256`, `size`, `mime`, `originalPath`,
`modTime`, `takenAt`, `width`, `height`, `thumb` {`file`, `w`, `h`, `placeholder`}, `archivedAt`, `rebuilt`,
`restored` {`path`, `size`, `etag`, `modTime`}.
Unknown top-level fields are kept. A record never holds credentials.

`restored` is on the drive record only. It notes the file a restore left there. The item counts as **on the drive**
while the file at `path` still has that size and ETag (without ETags: that modification time); otherwise, and whenever
it cannot be told, it does not. A note with a path that is not a clean path outside `/.odraz`, or with another size
than the item's, is ignored.

Records are **untrusted input**. A record is refused unless its id is a ULID matching its file name, `originalPath` is
a clean path outside `/.odraz` (in any case of letters), `target.key` is exactly the item's own object, and the thumbnail name is its own.

A target's `endpoint` with user info, a query or a fragment (`@`, `?`, `#`) could carry a credential. Such a
descriptor is refused when connecting and in the manifest, and a record naming one cannot be restored or deleted
(`ErrWrongTarget`, without repeating it). `List` still returns that record as it is on the drive.

## Archive

1. The file is streamed to the target once, while its SHA-256 and the target's check are computed.
2. The copy is verified: by the target's checksum (no download), or by reading it back if that cannot decide or if
   `VerifyDownload` is set. The record copy is verified the same way.
3. The thumbnail is copied to the target (a failure here does not fail the item), then the thumbnail and the drive
   record are written to the drive, the record last.
4. The file is looked at again. Changed: everything is undone and the file stays. Gone: the archive is kept.
   Unchanged: it is deleted, on condition that it is still unchanged where the drive can promise that (see Limits).
   A refused delete counts as changed. When a later run is finishing an earlier one, a changed file stays and so
   does the earlier record, whose verified copy holds the content as it was; the next run archives the file anew.

Running `Archive` again after a failure finishes the job. The same happens for a restored file that is unchanged,
at its noted path or the original one: the copy in the target is verified and the file removed, without an upload. A
thumbnail missing from the target is stored then, unless it is a placeholder.

## Restore, delete, rescan

- **Restore** never overwrites (`name (restored).ext`, then `(restored 2)` ..., only where a different file is in the
  way), reads the restored file back, and notes it in the drive record. The copy in the target, the records and the
  thumbnails **stay**. While the noted file is there, restoring again does nothing. It needs a writable drive only.
  A file whose version changes while it is checked is read again, up to three times. A "(restored)" name that another
  operation of the process is working on is passed over.
- **Delete** removes every version of the original in the target, then the records and thumbnails; never a file on
  the drive. Told that the restored file stays (`KeepsFile`), it first reads that file, and unless it is the noted
  version with the item's content, deletes nothing (`ErrFileGone`).
- **Rescan** recreates missing drive records from the target's copies, only for items whose original is complete in the
  target and absent from the drive. A copy of a file that a drive record already has (same checksum, size and
  original path) is not recorded a second time: it is reported as "already archived as <ID>"; of several copies
  without a record the newest is taken. Everything else is reported as an orphan. No original is downloaded: the thumbnail is the target's copy if that is a picture
  of at most 1 MiB, else a placeholder. Nothing on
  the drive is overwritten: a thumbnail left there is kept, and a record that cannot be used is reported as a
  problem and left alone.

## Limits

- Archive, Restore, Delete and Rescan of one file or item take turns within a process. Across processes or devices the application
  must not run them on the same file at once; the library re-checks the record and the file just before removing
  anything, which narrows but cannot close that window.
- A **drive key must belong to one drive only** (use `DriveKey(server, account, drive)`): drives sharing a key and a
  target would be offered, and could permanently delete, each other's files.
- After a restore whose write failed, whatever is at that path is left alone; the next try uses a "(restored)" name.
- A change to the file between the last look and the delete is caught only by a drive that deletes conditionally
  (`files.ConditionalDeleter`, `If-Match`): of the SDK's drives, **Nextcloud**. On every other drive, among them
  **OpenCloud** (it ignores `If-Match` on DELETE), generic WebDAV and S3, the window stays open: such a change is
  not detected and the changed file is deleted.
- The servers' trash bins keep deleted files: space is freed when they are emptied (see `testenv/README.md`).
- Videos get a placeholder thumbnail unless the application supplies a frame; so do pictures Go cannot decode
  (HEIC, AVIF) when the server has no preview.
- Rescan reads the drive records when it starts: a file archived while it runs can still get a second record.
- If a damaged copy is found while finishing an earlier run, the file is archived again and the old record stays.
- Memory per item: one upload part (16 MiB for most files), plus at most 20 MiB while a thumbnail is made from the
  file itself, plus the decoded picture, at most about 200 MiB (larger ones, such as progressive JPEGs over about 13 megapixels,
  get a placeholder unless the server or the application supplies an image).
