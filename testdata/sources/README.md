# Invented source fixtures

Every HTML file here was authored for this offline test corpus. The layouts, Vietnamese hymn titles and verses, pen names, categories, and asset references are invented. Nothing here represents a real site's layout or a real hymn. There are no asset files; the links are display data and must never be fetched.

`synthetic/` is the valid corpus (14 documents). `invalid/` contains deliberately broken pages; do not import it as the demo corpus. The importer reads top-level `<slug>.html` files in name order and assigns each `/hymns/<slug>` on the configured `.invalid` origin. It ignores HTML canonical and base hints. It reads local paths only; there is no URL discovery or fetching. Use a fresh state database if changing the configured origin.

From the repository root, with dependencies already cached:

```sh
GOPROXY=off GOTOOLCHAIN=local go run -tags sqlite_fts5 ./cmd/hymncrawl \
  -config config/sources.example.json -fixtures testdata/sources/synthetic \
  -state /tmp/hymn-fixtures.sqlite
```

Every fixture is validated before opening state. Reimporting unchanged fixtures is safe. The importer upserts successful fixtures and does not delete any previously imported pages absent from the fixture directory.

## Relevance starting points

| Slug | Title | Other query ideas |
| --- | --- | --- |
| `manh-trang` | Mảnh Trăng Dành Đức Mẹ | `duc me`, `manh trang`, alternate title `Trăng Cất Trong Túi`, composer `Bút Lam Mơ`, lyricist `Mực Khói`, opening `Con treo mảnh trăng nhỏ` |
| `hat-suong` | Thánh Ca Hạt Sương | `thanh ca`, `thanh ca hat suong`, alternate title `Sương Cất Lời`, composers `Phím Rêu` and `Dây Lá Non`, lyric phrase `đường chỉ bạc` |
| `den-vuon` | Đèn Vườn Lam | `den vuon lam`, opening `Ai quên ngọn đèn giữa luống cúc`, lyric phrase `vệt xanh chín muộn` |
| `dai-may` | Dải Mây Tím | `DAI MAY TIM`, alternate title `Mây Gấp Tư`, lyricist `Sợi Vải Biếc` (no lyrics) |
| `chuong-giay` | Chuông Giấy Bên Hiên | `chuong giay`, alternate title `Hiên Gấp Nếp`, lyric phrase `nếp gấp thứ bảy` |
| `gio-nau` | Tờ Nhạc Gió Nâu | `to nhac gio nau`, composer `Đèn Vườn Lam`, lyric phrase `bụi quế` |
| `them-mua` | Nhịp Gõ Trên Thềm Mưa | `nhip go`, opening `Giọt đầu gõ lên ô cửa đất`, lyric phrase `thềm ướt nghiêng` |
| `vet-nang` | Vệt Nắng Trong Lọ | `vet nang`, alternate title `Lọ Thủy Tinh Thức Giấc`, lyric phrase `rót ra một vệt nắng mềm` |
| `ru-vuon` | Hạt Sương Ru Vườn | `ru vuon`, lyricist `Chấm Nắng Mỏng`, lyric phrase `hạt cải nằm mơ` |
| `ban-do` | Bản Đồ Mùa Gió | `ban do mua gio`, lyric phrase `la bàn bằng vỏ bưởi` |
| `muc-xanh` | Mực Xanh Bên Cửa Sổ | `muc xanh`, composer `Ngòi Cỏ`, lyric phrase `chim sẻ chấm mực` |
| `loi-gach` | Lối Gạch Nghe Mưa | `loi gach`, alternate title `Lối Nhỏ Ướt Vai`, opening `Mưa khâu lối gạch` |
| `dong-kenh` | Khúc Đáp Dòng Kênh | `khuc dap`, lyric phrase `con thuyền giấy lật bóng` |
| `mam-nhac` | Mầm Nhạc Qua Đá | `mam nhac`, alternate title `Nốt Mầm`, lyric phrase `hòn cuội đếm nhịp` |

For field weighting, `Đèn Vườn Lam` is a title, a composer on `gio-nau`, and a lyric phrase on `vet-nang`. `Thánh Ca` and `Đức Mẹ` also occur in lyrics away from their titles; `Hạt Sương` occurs in two titles. `dai-may` has opening text but no lyrics. `chuong-giay` contains intentionally misnested tags that the HTML parser recovers. The two supported layouts are marked `folio-v1` and `card-v1`; both explicitly declare whether lyrics are present, so disappearance of a required lyric block fails the import instead of overwriting stored lyrics with blanks.
