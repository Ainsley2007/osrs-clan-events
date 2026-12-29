package discord

import (
	"net/url"
	"strings"

	"osrs-events/internal/database"
)

const wikiImages = "https://oldschool.runescape.wiki/images/"

// bossPictures has the picture on the OSRS Wiki of each boss, by its name in
// the pool in lower case.
var bossPictures = map[string]string{
	"abyssal sire":                      "Abyssal_Sire_(phase_1).png",
	"alchemical hydra":                  "Alchemical_Hydra_(serpentine).png",
	"amoxliatl":                         "Amoxliatl.png",
	"araxxor":                           "Araxxor.png",
	"barrows chests":                    "Chest_(Barrows).png",
	"callisto":                          "Callisto.png",
	"cerberus":                          "Cerberus.png",
	"chambers of xeric":                 "Chambers_of_Xeric_logo.png",
	"chambers of xeric: challenge mode": "Chambers_of_Xeric_logo.png",
	"chaos fanatic":                     "Chaos_Fanatic.png",
	"commander zilyana":                 "Commander_Zilyana.png",
	"corporeal beast":                   "Corporeal_Beast.png",
	"crazy archaeologist":               "Crazy_archaeologist.png",
	"dagannoth kings":                   "Fighting_Dagannoth_Kings.png",
	"deranged archaeologist":            "Deranged_archaeologist.png",
	"doom of mokhaiotl":                 "Doom_of_Mokhaiotl.png",
	"duke sucellus":                     "Duke_Sucellus.png",
	"general graardor":                  "General_Graardor.png",
	"giant mole":                        "Giant_Mole.png",
	"grotesque guardians":               "Fighting_Grotesque_Guardians.png",
	"hespori":                           "Hespori.png",
	"kalphite queen":                    "Kalphite_Queen.png",
	"king black dragon":                 "King_Black_Dragon.png",
	"kraken":                            "Kraken.png",
	"kree'arra":                         "Kree'arra.png",
	"k'ril tsutsaroth":                  "K'ril_Tsutsaroth.png",
	"lunar chests":                      "Lunar_Chest_(closed).png",
	"maggot king":                       "Maggot_King.png",
	"mimic":                             "Mimic_detail.png",
	"nex":                               "Nex.png",
	"nightmare":                         "The_Nightmare.png",
	"phantom muspah":                    "Phantom_Muspah_(ranged).png",
	"sarachnis":                         "Sarachnis.png",
	"scorpia":                           "Scorpia.png",
	"scurrius":                          "Scurrius.png",
	"shellbane gryphon":                 "Shellbane_gryphon.png",
	"skotizo":                           "Skotizo.png",
	"sol heredit":                       "Sol_Heredit.png",
	"tempoross":                         "Tempoross.png",
	"the fractured archive":             "The_Fractured_Archive_logo.png",
	"the gauntlet":                      "The_Gauntlet.png",
	"the hueycoatl":                     "The_Hueycoatl.png",
	"the leviathan":                     "The_Leviathan.png",
	"the royal titans":                  "Fighting_Royal_Titans.png",
	"the whisperer":                     "The_Whisperer.png",
	"theatre of blood":                  "Theatre_of_Blood_logo.png",
	"theatre of blood: hard mode":       "Theatre_of_Blood_logo.png",
	"thermonuclear smoke devil":         "Thermonuclear_smoke_devil.png",
	"tombs of amascut":                  "Tombs_of_Amascut.png",
	"tzkal-zuk":                         "TzKal-Zuk.png",
	"tztok-jad":                         "TzTok-Jad.png",
	"vardorvis":                         "Vardorvis.png",
	"venenatis":                         "Venenatis.png",
	"vet'ion":                           "Vet'ion.png",
	"vorkath":                           "Vorkath.png",
	"wintertodt":                        "Howling_Snow_Storm.gif",
	"yama":                              "Yama.png",
	"zalcano":                           "Zalcano.png",
	"zulrah":                            "Zulrah_(serpentine).png",
}

// skillPictures has the icon on the OSRS Wiki of each skill, by its name in
// lower case.
var skillPictures = map[string]string{
	"agility":      "Agility_icon_(detail).png",
	"attack":       "Attack_icon_(detail).png",
	"construction": "Construction_icon_(detail).png",
	"cooking":      "Cooking_icon_(detail).png",
	"crafting":     "Crafting_icon_(detail).png",
	"defence":      "Defence_icon_(detail).png",
	"farming":      "Farming_icon_(detail).png",
	"firemaking":   "Firemaking_icon_(detail).png",
	"fishing":      "Fishing_icon_(detail).png",
	"fletching":    "Fletching_icon_(detail).png",
	"herblore":     "Herblore_icon_(detail).png",
	"hitpoints":    "Hitpoints_icon_(detail).png",
	"hunter":       "Hunter_icon_(detail).png",
	"magic":        "Magic_icon_(detail).png",
	"mining":       "Mining_icon_(detail).png",
	"prayer":       "Prayer_icon_(detail).png",
	"ranged":       "Ranged_icon_(detail).png",
	"runecraft":    "Runecraft_icon_(detail).png",
	"sailing":      "Sailing_icon.png",
	"slayer":       "Slayer_icon_(detail).png",
	"smithing":     "Smithing_icon_(detail).png",
	"strength":     "Strength_icon_(detail).png",
	"thieving":     "Thieving_icon_(detail).png",
	"woodcutting":  "Woodcutting_icon_(detail).png",
}

// metricPicture returns the address of a picture for a boss or a skill, or ""
// if there is none.
func metricPicture(eventType database.EventType, name string) string {
	name = strings.ToLower(name)
	if eventType == database.EventTypeSOTW {
		if file := skillPictures[name]; file != "" {
			return wikiImages + url.PathEscape(file)
		}
		return ""
	}
	file := bossPictures[name]
	if file == "" {
		return ""
	}
	file = url.PathEscape(file)
	return wikiImages + "thumb/" + file + "/280px-" + file
}
