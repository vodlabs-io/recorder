# Translating the app

The desktop app and the Web UI speak English, Spanish (`es`) and Portuguese
(Brazil) (`pt-BR`). Users pick a language in **Settings › General ›
Language**, or leave it on **System** to follow their computer's languages in
order: Spanish from Mexico gets `es`, Portuguese from Portugal gets `pt-BR`,
and a language the app doesn't have falls through to the next one the user
listed, then to English.

Fixes to a translation are welcome as pull requests. To add a language, open
an issue first: each one needs a reviewer who speaks it.

## Where the text is

Every message is in a JSON catalog under
[`shared/i18n/locales`](../shared/i18n/locales), one folder per language and
one file per screen or area:

- `en/` is the source. Messages are written in English first, in the code's
  pull request.
- `es/`, `pt-BR/`: translations, with the same file names and keys.
- `desktop.json` is the desktop app's own text: the tray menu, notifications
  and the app menu.

Some text stays in English on purpose: the `vod` command-line tool, logs,
diagnostics and bug reports (maintainers read them), and messages that come
from the recorder service itself.

## The format

The catalogs use [i18next's JSON format](https://www.i18next.com/misc/json-format):

- `{{name}}` is filled in by the app. Keep every one, spelled the same;
  `{{count, number}}` keeps its format too. `{{app}}`, `{{brand}}` and
  `{{site}}` are product names, which are never translated.
- `<strong>…</strong>`, `<a>…</a>` and other tags wrap text the app styles or
  links. Keep the tags and translate the text inside. `<input/>` is where a
  number field goes, so move it to wherever it belongs in your sentence.
- A message with a count has one key per plural form: `files_one`,
  `files_other`, and for Spanish and Portuguese also `files_many` (used for
  round millions). Languages like Japanese only have `_other`. [CLDR's plural rules](https://www.unicode.org/cldr/charts/latest/supplemental/language_plural_rules.html)
  list each language's forms.

## Checking a translation

```sh
bun test shared/i18n        # placeholders, tags, plural forms, empty messages
bun run i18n:missing        # English messages a translation doesn't have yet
```

A message a translation lacks shows in English, so a catalog can be partly
done. To see a language in the app, pick it in Settings › General, in a
development build (`bun run web` for the Web UI) or a release.

## Words to use

Platform names, VOD and the product names stay as they are. Spanish uses
"tú"; Portuguese uses "você".

| English | Spanish (`es`) | Portuguese (`pt-BR`) |
|---|---|---|
| streamer | streamer | streamer |
| recording (a VOD being or having been recorded) | grabación | gravação |
| live | en vivo | ao vivo |
| VOD Archive | Biblioteca de VODs | Biblioteca de VODs |
| download folder | carpeta de descarga | pasta de download |
| archive folder | carpeta de archivado | pasta de arquivamento |
| scan folder | carpeta de lectura | pasta de leitura |
| recorder service (the daemon) | servicio de grabación | serviço de gravação |
| cleanup | limpieza | limpeza |
| protect, protected | proteger, protegido | proteger, protegido |
| favorite | favorito | favorito |
| encoding queue | cola de codificación | fila de codificação |
| merge parts | unir partes | juntar partes |
| monitor | monitorear | monitorar |
| check (whether a streamer is live) | verificar | verificar |
| sign in, sign out | iniciar sesión, cerrar sesión | entrar, sair |
| login (a saved platform sign-in) | sesión | login |
| Sharing | Compartir | Compartilhamento |
| Settings | Configuración | Configurações |
| Dashboard | Panel | Painel |
