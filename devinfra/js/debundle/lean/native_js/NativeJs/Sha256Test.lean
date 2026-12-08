module

import Hash.Sha256.Fast
import Hash.Sha256.Hex

public section

namespace NativeJs.Sha256Test

private def hexDigit? (char : Char) : Option Nat :=
  let value := char.toNat
  if value >= 48 && value <= 57 then
    some (value - 48)
  else if value >= 97 && value <= 102 then
    some (value - 87)
  else
    none

private def decodeHex? : List Char → Option (List UInt8)
  | [] => some []
  | high :: low :: rest => do
    let high ← hexDigit? high
    let low ← hexDigit? low
    let tail ← decodeHex? rest
    pure (UInt8.ofNat (high * 16 + low) :: tail)
  | [_] => none

private def bytesFromHex? (hex : String) : Option ByteArray := do
  let bytes ← decodeHex? hex.toList
  pure bytes.toByteArray

private def matchesVector (length : Nat) (messageHex digestHex : String) : Bool :=
  match bytesFromHex? messageHex with
  | some bytes => bytes.size == length && Hash.Sha256.Hex.encode (Hash.Sha256.Fast.sha256 bytes) == digestHex
  | none => false

/-!
The `abc` value is FIPS 180-4 Appendix B.1. The byte-oriented padding cases
are NIST CAVP byte-oriented known-answer records from the official
[`shabytetestvectors.zip`](https://csrc.nist.gov/CSRC/media/Projects/Cryptographic-Algorithm-Validation-Program/documents/shs/shabytetestvectors.zip)
archive (SHA-256 `929ef80b7b3418aca026643f6f248815913b60e01741a44bba9e118067f4c9b8`).
The `SHA256ShortMsg.rsp` file has SHA-256
`75e1cb83994638481808e225b9eb0c1ebd0c232d952ac42b61abce6363be283c`; it
contains lengths 0 through 64 bytes, including the 55, 56, 63, and 64 byte
padding boundaries below. Its zero-length record uses `Msg = 00` as a
placeholder; this test correctly hashes an empty message. NIST's
`SHA256LongMsg.rsp` file has SHA-256
`6fac36f37360bcf74ffcf4465c18e30d6d5a04cc90885b901fc3130c16060974` and
starts at 163 bytes, so the official archive contains no 65-byte case. These
vectors are informal known-answer checks, not CAVP validation.
-/

private def checkVector (length : Nat) (messageHex digestHex : String) : IO Unit := do
  unless matchesVector length messageHex digestHex do
    throw (IO.userError s!"SHA-256 did not match the {length}-byte known-answer vector")

def main : IO Unit := do
  checkVector 0 "" "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
  checkVector 3 "616263" "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"

  -- 55 bytes: padding and length fit in the current block.
  checkVector 55
    "3ebfb06db8c38d5ba037f1363e118550aad94606e26835a01af05078533cc25f2f39573c04b632f62f68c294ab31f2a3e2a1a0d8c2be51"
    "6595a2ef537a69ba8583dfbf7f5bec0ab1f93ce4c8ee1916eff44a93af5749c4"

  -- 56 bytes: padding spills into a second block.
  checkVector 56
    "2d52447d1244d2ebc28650e7b05654bad35b3a68eedc7f8515306b496d75f3e73385dd1b002625024b81a02f2fd6dffb6e6d561cb7d0bd7a"
    "cfb88d6faf2de3a69d36195acec2e255e2af2b7d933997f348e09f6ce5758360"

  -- 63 bytes: the final byte before the message block boundary.
  checkVector 63
    "e2f76e97606a872e317439f1a03fcd92e632e5bd4e7cbc4e97f1afc19a16fde92d77cbe546416b51640cddb92af996534dfd81edb17c4424cf1ac4d75aceeb"
    "18041bd4665083001fba8c5411d2d748e8abbfdcdfd9218cb02b68a78e7d4c23"

  -- 64 bytes: the complete input block is followed by a full padding block.
  checkVector 64
    "5a86b737eaea8ee976a0a24da63e7ed7eefad18a101c1211e2b3650c5187c2a8a650547208251f6d4237e661c7bf4c77f335390394c37fa1a9f9be836ac28509"
    "42e61e174fbb3897d6dd6cef3dd2802fe67b331953b06114a65c772859dfc1aa"

  -- 163 bytes: two complete message blocks before the final padded block.
  checkVector 163
    ("451101250ec6f26652249d59dc974b7361d571a8101cdfd36aba3b5854d3ae08" ++
     "6b5fdd4597721b66e3c0dc5d8c606d9657d0e323283a5217d1f53f2f284f57b8" ++
     "5c8a61ac8924711f895c5ed90ef17745ed2d728abd22a5f7a13479a462d71b56" ++
     "c19a74a40b655c58edfe0a188ad2cf46cbf30524f65d423c837dd1ff2bf462ac" ++
     "4198007345bb44dbb7b1c861298cdf61982a833afc728fae1eda2f87aa2c9480" ++
     "858bec")
    "3c593aa539fdcdae516cdf2f15000f6634185c88f505b39775fb9ab137a10aa2"

end NativeJs.Sha256Test

def main : IO Unit := NativeJs.Sha256Test.main

end
