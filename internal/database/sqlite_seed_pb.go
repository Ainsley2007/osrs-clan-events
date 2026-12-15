package database

import "fmt"

func (s *SQLiteStore) seedPBCategories() error {
	query := `
		INSERT INTO pb_categories (slug, display_name, group_name, group_order, display_order, is_active, embed_image_url)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET
			display_name = excluded.display_name,
			group_name = excluded.group_name,
			group_order = excluded.group_order,
			display_order = excluded.display_order,
			is_active = excluded.is_active,
			embed_image_url = excluded.embed_image_url`

	seeds := []struct {
		slug         string
		displayName  string
		groupName    string
		groupOrder   int
		displayOrder int
		imageURL     string
	}{
		{
			slug:         "inferno",
			displayName:  "The Inferno",
			groupName:    "Minigames",
			groupOrder:   1,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/TzKal-Zuk.png/138px-TzKal-Zuk.png",
		},
		{
			slug:         "fortis_colosseum",
			displayName:  "Fortis Colosseum",
			groupName:    "Minigames",
			groupOrder:   1,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Sol_Heredit.png/104px-Sol_Heredit.png",
		},
		{
			slug:         "fight_caves",
			displayName:  "Fight Caves",
			groupName:    "Minigames",
			groupOrder:   1,
			displayOrder: 3,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/TzTok-Jad.png/135px-TzTok-Jad.png",
		},
		{
			slug:         "duke_sucellus",
			displayName:  "Duke Sucellus",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Duke_Sucellus.png/280px-Duke_Sucellus.png",
		},
		{
			slug:         "duke_sucellus_awakened",
			displayName:  "Duke Sucellus (Awakened)",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Duke_Sucellus.png/280px-Duke_Sucellus.png",
		},
		{
			slug:         "the_leviathan",
			displayName:  "The Leviathan",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 3,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/The_Leviathan.png/280px-The_Leviathan.png",
		},
		{
			slug:         "the_leviathan_awakened",
			displayName:  "The Leviathan (Awakened)",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 4,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/The_Leviathan.png/280px-The_Leviathan.png",
		},
		{
			slug:         "vardorvis",
			displayName:  "Vardorvis",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 5,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Vardorvis.png/200px-Vardorvis.png",
		},
		{
			slug:         "vardorvis_awakened",
			displayName:  "Vardorvis (Awakened)",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 6,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Vardorvis.png/200px-Vardorvis.png",
		},
		{
			slug:         "the_whisperer",
			displayName:  "The Whisperer",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 7,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/The_Whisperer.png/120px-The_Whisperer.png",
		},
		{
			slug:         "the_whisperer_awakened",
			displayName:  "The Whisperer (Awakened)",
			groupName:    "DT2 Bosses",
			groupOrder:   2,
			displayOrder: 8,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/The_Whisperer.png/120px-The_Whisperer.png",
		},
		{
			slug:         "corrupted_gauntlet",
			displayName:  "Corrupted Gauntlet",
			groupName:    "Solo & Duo Bosses (A-Z)",
			groupOrder:   3,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Corrupted_Hunllef.png/280px-Corrupted_Hunllef.png",
		},
		{
			slug:         "demonic_brutus",
			displayName:  "Demonic Brutus",
			groupName:    "Solo & Duo Bosses (A-Z)",
			groupOrder:   3,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Demonic_Brutus.png/232px-Demonic_Brutus.png",
		},
		{
			slug:         "doom_of_mokhaiotl",
			displayName:  "Doom of Mokhaiotl (Delve 1-8)",
			groupName:    "Solo & Duo Bosses (A-Z)",
			groupOrder:   3,
			displayOrder: 3,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Doom_of_Mokhaiotl.png/390px-Doom_of_Mokhaiotl.png",
		},
		{
			slug:         "gauntlet",
			displayName:  "Gauntlet",
			groupName:    "Solo & Duo Bosses (A-Z)",
			groupOrder:   3,
			displayOrder: 4,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Crystalline_Hunllef.png/320px-Crystalline_Hunllef.png",
		},
		{
			slug:         "maggot_king",
			displayName:  "Maggot King",
			groupName:    "Solo & Duo Bosses (A-Z)",
			groupOrder:   3,
			displayOrder: 5,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Maggot_King.png/560px-Maggot_King.png",
		},
		{
			slug:         "phosanis_nightmare",
			displayName:  "Phosani's Nightmare",
			groupName:    "Solo & Duo Bosses (A-Z)",
			groupOrder:   3,
			displayOrder: 6,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/The_Nightmare.png/250px-The_Nightmare.png",
		},
		{
			slug:         "yama",
			displayName:  "Yama",
			groupName:    "Solo & Duo Bosses (A-Z)",
			groupOrder:   3,
			displayOrder: 7,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Yama.png/230px-Yama.png",
		},
		{
			slug:         "alchemical_hydra",
			displayName:  "Alchemical Hydra",
			groupName:    "Slayer Bosses (A-Z)",
			groupOrder:   4,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Alchemical_Hydra_%28electric%29.png/184px-Alchemical_Hydra_%28electric%29.png",
		},
		{
			slug:         "araxxor",
			displayName:  "Araxxor",
			groupName:    "Slayer Bosses (A-Z)",
			groupOrder:   4,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Araxxor.png/280px-Araxxor.png",
		},
		{
			slug:         "grotesque_guardians",
			displayName:  "Grotesque Guardians",
			groupName:    "Slayer Bosses (A-Z)",
			groupOrder:   4,
			displayOrder: 3,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Dusk_%282nd_form%29.png/300px-Dusk_%282nd_form%29.png",
		},
		{
			slug:         "phantom_muspah",
			displayName:  "Phantom Muspah",
			groupName:    "Slayer Bosses (A-Z)",
			groupOrder:   4,
			displayOrder: 4,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Phantom_Muspah_%28shielded%29.png/250px-Phantom_Muspah_%28shielded%29.png",
		},
		{
			slug:         "vorkath",
			displayName:  "Vorkath",
			groupName:    "Slayer Bosses (A-Z)",
			groupOrder:   4,
			displayOrder: 5,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Vorkath.png/280px-Vorkath.png",
		},
		{
			slug:         "zulrah",
			displayName:  "Zulrah",
			groupName:    "Slayer Bosses (A-Z)",
			groupOrder:   4,
			displayOrder: 6,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Zulrah_%28magma%29.png/250px-Zulrah_%28magma%29.png",
		},
		{
			slug:         "cox_solo",
			displayName:  "COX Solo",
			groupName:    "Chambers of Xeric - Normal",
			groupOrder:   5,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Tekton_%28enraged%29.png/220px-Tekton_%28enraged%29.png",
		},
		{
			slug:         "cox_trio",
			displayName:  "COX Trio",
			groupName:    "Chambers of Xeric - Normal",
			groupOrder:   5,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Ice_demon.png/170px-Ice_demon.png",
		},
		{
			slug:         "cox_cm_solo",
			displayName:  "COX CM Solo",
			groupName:    "Chambers of Xeric - Challenge Mode",
			groupOrder:   6,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Vasa_Nistirio.png/250px-Vasa_Nistirio.png",
		},
		{
			slug:         "cox_cm_trio",
			displayName:  "COX CM Trio",
			groupName:    "Chambers of Xeric - Challenge Mode",
			groupOrder:   6,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Muttadile.png/250px-Muttadile.png",
		},
		{
			slug:         "toa_expert_300_solo",
			displayName:  "TOA Expert 300 Solo",
			groupName:    "Tombs of Amascut",
			groupOrder:   7,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Elidinis%27_Warden_%28level-544%29.png/250px-Elidinis%27_Warden_%28level-544%29.png",
		},
		{
			slug:         "toa_expert_500_solo",
			displayName:  "TOA Expert 500 Solo",
			groupName:    "Tombs of Amascut",
			groupOrder:   7,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Tumeken%27s_Guardian_%28follower%29.png/250px-Tumeken%27s_Guardian_%28follower%29.png",
		},
		{
			slug:         "toa_expert_400_4man",
			displayName:  "TOA Expert 400 4-man",
			groupName:    "Tombs of Amascut",
			groupOrder:   7,
			displayOrder: 3,
			imageURL:     "https://oldschool.runescape.wiki/images/thumb/Akkhito_%28follower%29.png/147px-Akkhito_%28follower%29.png",
		},
		{
			slug:         "tfa_duo",
			displayName:  "TFA Duo",
			groupName:    "The Fractured Archive",
			groupOrder:   8,
			displayOrder: 1,
			imageURL:     "https://oldschool.runescape.wiki/images/Archive_Guardian.png",
		},
		{
			slug:         "tfa_trio",
			displayName:  "TFA Trio",
			groupName:    "The Fractured Archive",
			groupOrder:   8,
			displayOrder: 2,
			imageURL:     "https://oldschool.runescape.wiki/images/Bork.png",
		},
		{
			slug:         "tfa_4man",
			displayName:  "TFA 4-man",
			groupName:    "The Fractured Archive",
			groupOrder:   8,
			displayOrder: 3,
			imageURL:     "https://oldschool.runescape.wiki/images/Moia.png",
		},
		{
			slug:         "tfa_5man",
			displayName:  "TFA 5-man",
			groupName:    "The Fractured Archive",
			groupOrder:   8,
			displayOrder: 4,
			imageURL:     "https://oldschool.runescape.wiki/images/Ocellus.png",
		},
	}

	for _, seed := range seeds {
		if _, err := s.db.Exec(query, seed.slug, seed.displayName, seed.groupName, seed.groupOrder, seed.displayOrder, true, seed.imageURL); err != nil {
			return fmt.Errorf("seed pb category %s: %w", seed.slug, err)
		}
	}
	return nil
}
