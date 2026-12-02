package dlsite

import (
	"strings"

	"github.com/rosystain/dlma-api/internal/core"
)

// workTypeKinds maps DLsite's work_type code to a coarse kind.
//
// The codes are documented by observation, not by DLsite: SOU (sound/voice),
// MNG (manga), ADV (adventure), SLN (simulation), RPG, TBL (table), ETC, MOV
// (video), PZL (puzzle), ACN (action), SHT (shooting), QIZ (quiz), TYP (typing).
// Anything unlisted falls back to string matching, then to KindOther.
var workTypeKinds = map[string]core.Kind{
	"SOU": core.KindAudio,
	"ICG": core.KindComic,
	"MNG": core.KindComic,
	"ADV": core.KindGame,
	"SLN": core.KindGame,
	"RPG": core.KindGame,
	"TBL": core.KindGame,
	"ACN": core.KindGame,
	"SHT": core.KindGame,
	"PZL": core.KindGame,
	"QIZ": core.KindGame,
	"TYP": core.KindGame,
	"MOV": core.KindOther,
	"ETC": core.KindOther,
	"MUS": core.KindMusic,
	"MSC": core.KindMusic,
}

// kindFromWorkType resolves the coarse kind for a product.json record.
//
// Order of evidence, strongest first:
//  1. site_id — an explicit floor hint (books = comics, pro = games).
//  2. work_type code — stable enum.
//  3. work_type_string — localised label, used because DLsite adds codes over
//     time and the label degrades more gracefully than an unknown code.
func kindFromWorkType(siteID, code, label string) core.Kind {
	switch strings.ToLower(siteID) {
	case "books":
		return core.KindComic
	case "pro":
		return core.KindGame
	}
	if k, ok := workTypeKinds[strings.ToUpper(code)]; ok {
		return k
	}

	l := strings.ToLower(label)
	switch {
	case containsAny(l, "ボイス", "asmr", "音声", "voice", "サウンドノベル"):
		return core.KindAudio
	case containsAny(l, "マンガ", "コミック", "漫画", "manga", "comic", "cg"):
		return core.KindComic
	case containsAny(l, "ゲーム", "game", "アドベンチャー", "シミュレーション",
		"アクション", "シューティング", "パズル", "クイズ", "rpg"):
		return core.KindGame
	case containsAny(l, "音楽", "music", "サウンド"):
		return core.KindMusic
	}
	return core.KindOther
}

func containsAny(haystack string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}
