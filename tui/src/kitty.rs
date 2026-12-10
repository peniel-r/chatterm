//! Images drawn with plain Kitty graphics placements, written next to
//! ratatui's own output.
//!
//! ratatui-image's Kitty mode draws with Unicode placeholders. Terminals that
//! only render ordinary placements, like termica, show nothing for those. A
//! plain placement is put at a cell, over the text, and stays there until it is
//! deleted, so after every frame the layer places whatever changed.
//!
//! A full repaint (`ESC [ 2 J`, which ratatui does when the window size
//! changes) deletes pictures and placements for good, so [`Layer::forget`]
//! must be called then: the pictures are sent again.

use std::collections::HashMap;
use std::io::Cursor;

use image::ImageFormat;
use image::imageops::FilterType;

/// Beyond this many pictures the terminal's copies are dropped and sent again
/// when needed.
const MAX_SENT: usize = 48;
/// The long side of a transmitted picture: larger ones are scaled down.
const MAX_PIXELS: u32 = 1280;
/// Base64 bytes per transmission chunk.
const CHUNK: usize = 4096;

/// A picture the screen should show, and the cells it covers.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Wanted {
    pub path: String,
    pub col: u16,
    pub row: u16,
    pub cols: u16,
    pub rows: u16,
}

/// One placement on the screen: the picture's terminal id and its cells.
#[derive(Clone, Debug, PartialEq, Eq)]
struct Placed {
    id: u32,
    col: u16,
    row: u16,
    cols: u16,
    rows: u16,
}

#[derive(Default)]
pub struct Layer {
    /// Terminal id by path; None for a file that can't be read, so it is not
    /// decoded again every frame.
    sent: HashMap<String, Option<u32>>,
    next_id: u32,
    shown: Vec<Placed>,
}

fn apc(params: &str, payload: &str) -> String {
    if payload.is_empty() {
        format!("\x1b_G{params}\x1b\\")
    } else {
        format!("\x1b_G{params};{payload}\x1b\\")
    }
}

impl Layer {
    /// The terminal lost everything it was showing (a full repaint): the next
    /// [`Layer::sync`] sends and places the pictures again.
    pub fn forget(&mut self) {
        self.sent.clear();
        self.shown.clear();
    }

    /// Takes every picture off the screen and out of the terminal's memory.
    pub fn clear(&mut self) -> String {
        self.forget();
        apc("a=d,d=A,q=2", "")
    }

    /// The bytes that make the screen show `wanted`, empty if it already does.
    pub fn sync(&mut self, wanted: &[Wanted]) -> String {
        let mut out = String::new();
        let mut want = vec![];
        for w in wanted {
            if w.cols == 0 || w.rows == 0 {
                continue;
            }
            let id = match self.sent.get(&w.path) {
                Some(Some(id)) => *id,
                Some(None) => continue,
                None => {
                    if self.sent.len() >= MAX_SENT {
                        out += &apc("a=d,d=A,q=2", "");
                        self.sent.clear();
                    }
                    let sent = self.transmit(&w.path);
                    self.sent.insert(w.path.clone(), sent.as_ref().map(|s| s.0));
                    let Some((id, data)) = sent else { continue };
                    out += &data;
                    id
                }
            };
            want.push(Placed {
                id,
                col: w.col,
                row: w.row,
                cols: w.cols,
                rows: w.rows,
            });
        }
        if want == self.shown {
            return out;
        }

        out += &apc("a=d,d=a,q=2", ""); // all placements; the pictures stay for next time
        if !want.is_empty() {
            out += "\x1b7"; // save the cursor: ratatui owns it
            for (i, p) in want.iter().enumerate() {
                out += &format!("\x1b[{};{}H", p.row + 1, p.col + 1);
                out += &apc(
                    &format!(
                        "a=p,i={},p={},c={},r={},C=1,z=1,q=2",
                        p.id,
                        i + 1,
                        p.cols,
                        p.rows
                    ),
                    "",
                );
            }
            out += "\x1b8";
        }
        self.shown = want;
        out
    }

    /// The transmission of the picture at `path`: a PNG, scaled down if large,
    /// in chunks. None if it can't be read.
    fn transmit(&mut self, path: &str) -> Option<(u32, String)> {
        let mut img = image::open(path).ok()?;
        if img.width().max(img.height()) > MAX_PIXELS {
            img = img.resize(MAX_PIXELS, MAX_PIXELS, FilterType::Triangle);
        }
        let mut png = vec![];
        img.write_to(&mut Cursor::new(&mut png), ImageFormat::Png)
            .ok()?;

        self.next_id += 1;
        let id = self.next_id;
        let data = base64(&png);
        let mut out = String::new();
        let chunks: Vec<&str> = data
            .as_bytes()
            .chunks(CHUNK)
            .map(|c| std::str::from_utf8(c).unwrap_or_default())
            .collect();
        for (i, chunk) in chunks.iter().enumerate() {
            let more = u8::from(i + 1 < chunks.len());
            let params = if i == 0 {
                format!("a=t,i={id},f=100,q=2,m={more}")
            } else {
                format!("m={more}")
            };
            out += &apc(&params, chunk);
        }
        Some((id, out))
    }
}

/// Standard base64 with padding.
fn base64(data: &[u8]) -> String {
    const A: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::with_capacity(data.len().div_ceil(3) * 4);
    for c in data.chunks(3) {
        let n = (u32::from(c[0]) << 16)
            | (u32::from(*c.get(1).unwrap_or(&0)) << 8)
            | u32::from(*c.get(2).unwrap_or(&0));
        out.push(A[(n >> 18) as usize & 63] as char);
        out.push(A[(n >> 12) as usize & 63] as char);
        out.push(if c.len() > 1 { A[(n >> 6) as usize & 63] as char } else { '=' });
        out.push(if c.len() > 2 { A[n as usize & 63] as char } else { '=' });
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn base64_matches_the_standard_vectors() {
        for (plain, encoded) in [
            ("", ""),
            ("f", "Zg=="),
            ("fo", "Zm8="),
            ("foo", "Zm9v"),
            ("foob", "Zm9vYg=="),
            ("fooba", "Zm9vYmE="),
            ("foobar", "Zm9vYmFy"),
        ] {
            assert_eq!(base64(plain.as_bytes()), encoded, "{plain:?}");
        }
        assert_eq!(base64(&[0xfb, 0xff, 0xfe]), "+//+");
    }

    /// A PNG of w x h noise (hard to compress) in a temp file.
    fn picture(name: &str, w: u32, h: u32, noise: bool) -> String {
        let path = std::env::temp_dir().join(format!("wa-kitty-{}-{name}.png", std::process::id()));
        let img = image::RgbImage::from_fn(w, h, |x, y| {
            if noise {
                let v = x.wrapping_mul(2654435761) ^ y.wrapping_mul(40503);
                image::Rgb([v as u8, (v >> 8) as u8, (v >> 16) as u8])
            } else {
                image::Rgb([x as u8, y as u8, 99])
            }
        });
        img.save(&path).unwrap();
        path.to_string_lossy().into_owned()
    }

    fn want(path: &str, col: u16, row: u16) -> Wanted {
        Wanted { path: path.into(), col, row, cols: 20, rows: 10 }
    }

    fn count(haystack: &str, needle: &str) -> usize {
        haystack.matches(needle).count()
    }

    #[test]
    fn places_once_and_only_retransmits_after_a_forget() {
        let pic = picture("once", 200, 100, false);
        let mut l = Layer::default();

        let seq = l.sync(&[want(&pic, 10, 5)]);
        assert_eq!(count(&seq, "a=t,i=1,f=100"), 1, "transmitted once");
        // Placed at the 1-based cursor position, between a cursor save and restore.
        assert!(seq.contains("\x1b7\x1b[6;11H\x1b_Ga=p,i=1,p=1,c=20,r=10,C=1,z=1,q=2\x1b\\\x1b8"));
        assert!(seq.find("a=d,d=a").unwrap() > seq.find("a=t").unwrap(), "delete follows the transmission");

        assert_eq!(l.sync(&[want(&pic, 10, 5)]), "", "nothing changed");

        // Moved: placed again, but not sent again.
        let seq = l.sync(&[want(&pic, 12, 5)]);
        assert!(!seq.contains("a=t") && seq.contains("a=p,i=1"), "{seq:?}");

        // Scrolled out: only the delete.
        let seq = l.sync(&[]);
        assert!(seq.contains("a=d,d=a") && !seq.contains("a=p"), "{seq:?}");
        assert_eq!(l.sync(&[]), "");

        // A full repaint deleted the picture itself: send it again.
        l.forget();
        let seq = l.sync(&[want(&pic, 12, 5)]);
        assert_eq!(count(&seq, "a=t,i=2,f=100"), 1, "{seq:?}");
        assert!(seq.contains("a=p,i=2"));
    }

    #[test]
    fn clear_deletes_the_pictures_too() {
        let pic = picture("clear", 20, 20, false);
        let mut l = Layer::default();
        l.sync(&[want(&pic, 0, 0)]);
        assert!(l.clear().contains("a=d,d=A"));
        assert!(l.sync(&[want(&pic, 0, 0)]).contains("a=t"), "sent again after clear");
    }

    #[test]
    fn large_pictures_are_scaled_and_chunked() {
        let pic = picture("big", 3000, 1500, true);
        let mut l = Layer::default();
        let seq = l.sync(&[want(&pic, 0, 0)]);
        let chunks: Vec<(&str, &str)> = seq
            .split("\x1b_G")
            .skip(1)
            .filter_map(|c| c.split_once(';'))
            .filter(|(p, _)| p.contains("m="))
            .collect();
        assert!(chunks.len() > 1, "a noisy picture needs several chunks");
        for (i, (params, data)) in chunks.iter().enumerate() {
            let data = data.trim_end_matches("\x1b\\");
            assert!(data.len() <= CHUNK, "chunk {i} is {} bytes", data.len());
            let last = i + 1 == chunks.len();
            assert!(params.ends_with(if last { "m=0" } else { "m=1" }), "{params}");
        }
        // The first chunk starts a PNG that is at most MAX_PIXELS wide.
        let first = chunks[0].1.trim_end_matches("\x1b\\");
        assert!(first.starts_with("iVBORw0KGgo"), "not a PNG: {first:.20}");
    }

    #[test]
    fn unreadable_pictures_are_skipped_without_retrying() {
        let mut l = Layer::default();
        let missing = "no/such/picture.png";
        assert_eq!(l.sync(&[want(missing, 0, 0)]), "");
        assert_eq!(l.sent.get(missing), Some(&None), "remembered as unreadable");
        assert_eq!(l.sync(&[want(missing, 0, 0)]), "");
    }

    #[test]
    fn old_pictures_are_freed_beyond_the_cap() {
        let mut l = Layer::default();
        let mut last = String::new();
        for i in 0..=MAX_SENT {
            let pic = picture(&format!("cap{i}"), 8, 8, false);
            last = l.sync(&[want(&pic, 0, 0)]);
        }
        assert!(
            last.starts_with("\x1b_Ga=d,d=A,q=2\x1b\\"),
            "the terminal's copies are freed before the next picture is sent: {last:.60}"
        );
        assert_eq!(l.sent.len(), 1, "only the new picture is remembered");
    }
}
