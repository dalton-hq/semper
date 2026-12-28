package oauth

// matchWords are the match words a request shows on Semper's page and in the
// app (DECISIONS 283): 256 plain, short nouns, so one random byte picks one
// with no bias and two requests rarely share one.
var matchWords = [256]string{
	"otter", "badger", "beaver", "bison", "camel", "crane", "dingo", "eagle", "falcon", "ferret", "finch",
	"gecko", "heron", "hippo", "ibis", "koala", "lemur", "llama", "lynx", "magpie", "marmot", "moose", "newt",
	"osprey", "panda", "parrot", "pelican", "penguin", "puffin", "quail", "rabbit", "raven", "robin", "salmon",
	"seal", "sparrow", "stork", "swan", "tapir", "tiger", "toucan", "trout", "turtle", "walrus", "whale",
	"wombat", "zebra", "yak", "owl", "fox", "elk", "emu", "hare", "lark", "mole", "orca", "pony", "wren",
	"dove", "goose", "bear", "deer", "frog", "apple", "apricot", "banana", "cherry", "coconut", "fig", "grape",
	"guava", "kiwi", "lemon", "lime", "mango", "melon", "olive", "orange", "papaya", "peach", "pear", "plum",
	"quince", "raisin", "acorn", "almond", "basil", "cedar", "clover", "daisy", "fern", "garlic", "ginger",
	"hazel", "iris", "ivy", "lily", "lotus", "maple", "mint", "moss", "oak", "orchid", "pine", "poppy", "rose",
	"sage", "tulip", "willow", "birch", "aspen", "bamboo", "cactus", "cotton", "pepper", "pumpkin", "radish",
	"tomato", "walnut", "cashew", "pecan", "carrot", "celery", "anchor", "arrow", "banjo", "barrel", "basket",
	"beacon", "bell", "bottle", "bucket", "button", "cabin", "candle", "canoe", "canvas", "castle", "chalk",
	"compass", "cookie", "copper", "crayon", "crystal", "drum", "engine", "feather", "flute", "garden", "glove",
	"hammer", "harbor", "helmet", "island", "jacket", "kettle", "kite", "ladder", "lantern", "magnet", "marble",
	"meadow", "mirror", "mitten", "needle", "noodle", "ocean", "paddle", "pebble", "pencil", "piano", "pillow",
	"planet", "pocket", "puzzle", "quilt", "river", "rocket", "saddle", "sail", "sandal", "shell", "shovel",
	"silver", "sled", "spoon", "stamp", "star", "statue", "summit", "sunset", "teapot", "tent", "thimble",
	"ticket", "timber", "tower", "trumpet", "tunnel", "valley", "velvet", "violin", "wagon", "whistle",
	"window", "yarn", "zipper", "cloud", "comet", "desert", "forest", "glacier", "harp", "igloo", "jungle",
	"lagoon", "meteor", "orbit", "prairie", "reef", "canyon", "breeze", "pearl", "amber", "coral", "frost",
	"honey", "nectar", "quartz", "ruby", "topaz", "jade", "cobalt", "indigo", "brick", "bridge", "cliff",
	"dune", "fjord", "geyser", "hill", "lake", "marsh", "pond", "spring", "stone", "storm", "thunder", "tide",
	"volcano", "wave", "wind", "cinnamon", "muffin", "pancake", "pretzel",
}
