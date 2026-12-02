package encodingx

// Guess returns the WHATWG name of the guessed encoding for the bytes fed so
// far. If allowUTF8 is false, the result is never "UTF-8".
func (d *Detector) Guess(allowUTF8 bool) string {
	if !d.nonASCIISeen && d.escSeen && d.isoAlive {
		return "ISO-2022-JP"
	}
	if d.utf8Alive {
		if allowUTF8 {
			return "UTF-8"
		}
		return "windows-1252"
	}
	sbScores, sbOK, punct := d.sb.scores()
	cjkNames := [numCJK]string{"GBK", "EUC-JP", "EUC-KR", "Shift_JIS", "Big5"}

	encoding := "windows-1252"
	var max int64
	for i := firstNormal; i < numCandidate; i++ {
		var score int64
		var ok bool
		var name string
		if i < firstNormal+numCJK {
			score, ok, name = d.cjkScore[i-firstNormal], d.cjkAlive[i-firstNormal], cjkNames[i-firstNormal]
		} else {
			k := i - 7
			score, ok, name = sbScores[k], sbOK[k], sbData[k].encoding
		}
		if ok && score > max {
			max = score
			encoding = name
		}
	}
	if sbOK[bitVisual] {
		visualScore := sbScores[bitVisual]
		if (visualScore > max || encoding == "windows-1255") && punct[1] > punct[0] {
			encoding = "ISO-8859-8"
		}
	}
	return encoding
}
