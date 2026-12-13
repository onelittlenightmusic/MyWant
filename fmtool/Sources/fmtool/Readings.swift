import Foundation

/// How Japanese words are read, by the system's Japanese dictionary — for a
/// translation to write a name as it is said (中野新橋 → Nakano Shinbashi)
/// rather than as a small model guesses it from its characters.
///
/// `fmtool --readings`: lines of text on stdin, one each; printed, for each
/// line, its words in order, each with its reading in Latin letters
/// (kCFStringTokenizerAttributeLatinTranscription, the Japanese locale's).
/// Needs no model, so it is answered before one is looked for.
struct ReadingsResult: Codable {
    /// Per line: its words, each [surface, reading].
    let lines: [[[String]]]
}

func readings(of text: String) -> [[String]] {
    let cf = text as CFString
    let tokenizer = CFStringTokenizerCreate(
        nil, cf, CFRange(location: 0, length: CFStringGetLength(cf)),
        kCFStringTokenizerUnitWord, Locale(identifier: "ja_JP") as CFLocale)
    var words: [[String]] = []
    while CFStringTokenizerAdvanceToNextToken(tokenizer) != [] {
        let range = CFStringTokenizerGetCurrentTokenRange(tokenizer)
        let surface = (text as NSString).substring(with: NSRange(location: range.location, length: range.length))
        let latin = CFStringTokenizerCopyCurrentTokenAttribute(tokenizer, kCFStringTokenizerAttributeLatinTranscription) as? String ?? ""
        words.append([surface, latin])
    }
    return words
}

func runReadings() -> Never {
    var lines: [[[String]]] = []
    while let line = readLine(strippingNewline: true) {
        lines.append(readings(of: line))
    }
    do {
        let data = try JSONEncoder().encode(ReadingsResult(lines: lines))
        print(String(decoding: data, as: UTF8.self))
        exit(0)
    } catch {
        printErr("readings failed: \(error.localizedDescription)")
        exit(1)
    }
}
