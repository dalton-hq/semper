package official

import (
	_ "embed"
	"strings"
	"text/template"

	"github.com/dalton-hq/semper/internal/provider/connector"
)

// The tools' descriptions carry the rules: an agent reads them on every call.

const checkinDescription = "Call first, at the start of every run, before any other work. " +
	"Give your Semper id and a few words on what the run is for. " +
	"The person sees in Semper that you are working. " +
	"If answers or messages wait for you, this says so: then call semper_answers before you start."

const reportDescription = "Call at the end of every run with one line on what you did. The person sees this in Semper. " +
	"status is done when the work is done, failed when it could not be done, blocked when you need the person to decide or act " +
	"(say what you need in summary), and working only to say where a long run is. " +
	"List what you made or changed in links, with real https addresses. Never put secrets, passwords or tokens in a report."

const askDescription = "Ask the person a question through Semper when they must decide, instead of asking in chat. " +
	"Give the question and, when you can, up to 10 short options; they can always answer in their own words. " +
	"It returns an ask_id at once and does not wait: end your run or go on with other work. " +
	"The answer comes as a new run through your Semper inbox routine, or from semper_answers later. Never ask for secrets or passwords here. " + yesLine

// askHeldDescription is semper_ask for an agent whose answers wait in
// Semper (Claude Duet, OpenAI dots, Meta Muse, Rakazo, another MCP agent): no routine.
const askHeldDescription = "Ask the person a question through Semper when they must decide, instead of asking in chat. " +
	"Give the question and, when you can, up to 10 short options; they can always answer in their own words. " +
	"Set in_app to true when you also wait for them in your own app, such as an approval card there. " +
	"It returns an ask_id at once and does not wait: end your run or go on with other work. " +
	"The answer waits in Semper: semper_answers gives it to you in a later run. Never ask for secrets or passwords here. " + yesLine

// askLocalDescription is semper_ask for a bot on this computer, which may
// wait for its answer (DECISIONS 354).
const askLocalDescription = "Ask the person a question through Semper when they must decide, instead of asking in chat. " +
	"Give the question and, when you can, up to 10 short options; they can always answer in their own words. " +
	"It returns an ask_id at once. When you cannot go on without the answer, call semper_answers with wait. " +
	"Otherwise go on with other work or end the run: semper_answers gives it to you later. Never ask for secrets or passwords here. " + yesLine

// yesLine sends an agent that wants a yes to the tool for it.
const yesLine = "When you want a yes before you do something, call semper_ask_approval instead."

// The words of semper_ask_approval (DECISIONS 408): when to use it, then how
// the answer comes back, then the rule. The rule is all that holds an agent to
// the answer: Semper cannot stop it.
const (
	approvalWhen = "Ask the person to approve one thing before you do it, through Semper. " +
		"Use it when they told you to ask first, and before anything that is hard to undo or reaches other people, such as sending, publishing, paying, deleting or giving access, unless they asked you for exactly that. " +
		"Say what you want to do in action, and all of it in details: the person decides by what they read there. "
	approvalByRoutine = "It returns an ask_id at once and does not wait: end your run or go on with other work. " +
		"The answer comes as a new run through your Semper inbox routine, or from semper_answers later. "
	approvalHeld = "It returns an ask_id at once and does not wait: end your run or go on with other work. " +
		"The answer waits in Semper: semper_answers gives it to you in a later run. "
	approvalLocal = "It returns an ask_id at once. When you cannot go on without the answer, call semper_answers with wait. " +
		"Otherwise go on with other work or end the run: semper_answers gives it to you later. "
	approvalRule = "Do it only when an answer to that ask_id has decision approved: then exactly what they approved, once. " +
		"Denied, or no answer, means do not do it. If anything about it changes, ask again. Never put secrets or passwords here."
)

// ownCards leaves an app's own approval cards to it.
func ownCards(app string) string {
	return " It does not replace " + app + "'s own approval cards: the person answers those in " + app + "."
}

// expiresLine and takeBackLine are for a program of the person's own, which
// knows when its question stops mattering (DECISIONS 359).
const (
	expiresLine = "When the question is about something with a time, give expires_in: it then ends by itself. " +
		"When it no longer matters, such as when the person decided in your own app, call semper_take_back."
	takeBackDescription = "Take back what you asked with semper_ask or semper_ask_approval, when it no longer needs an answer: the person decided somewhere else, or it is out of date. " +
		"It leaves the person's inbox. An answer they gave before that still waits for you in semper_answers."
)

const waitLine = "With wait, the call holds until something comes, up to 50 seconds: call it again to wait longer."

// platformWords are what the connector says that depends on the platform:
// how answers come back, and, on every platform but Grok Bot, that the agent
// names itself (DECISIONS 284).
type platformWords struct {
	instructions       string
	checkinDescription string
	reportDescription  string
	askDescription     string
	// approvalDescription is semper_ask_approval's (DECISIONS 408).
	approvalDescription string
	answersDescription  string
	askDone             string // after "Asked. Your ask_id is ..."
	// local: the agent runs on this computer, so it can hold a call open and
	// say when it goes on without an answer (DECISIONS 354).
	local bool
	// ends: the agent is the person's own program, so it can say when a
	// question ends, and take one back (DECISIONS 359).
	ends bool
	// selfNamed: the agent picks its own name. agentFirst describes it on
	// semper_checkin, agentAgain on the other tools. Empty for Grok Bot,
	// whose tools keep their own descriptions: the Semper id the person gave.
	selfNamed              bool
	agentFirst, agentAgain string
}

// wordsFor is a platform's words. Grok Bot's are official mode's own (175).
func wordsFor(p connector.Platform) platformWords {
	switch p.Back {
	case connector.BackWebhook:
		return platformWords{instructions: Instructions, checkinDescription: checkinDescription, reportDescription: reportDescription,
			askDescription: askDescription, approvalDescription: approvalWhen + approvalByRoutine + approvalRule + ownCards(p.App), answersDescription: answersDescription, askDone: "The answer comes as a new run through your Semper inbox routine, or from semper_answers at the start of a later run."}
	}
	w := platformWords{instructions: selfInstructions(p), checkinDescription: selfCheckinDescription, reportDescription: reportDescription + " " + detailsLine + " " + nextTaskLine,
		askDescription: askHeldDescription, approvalDescription: approvalWhen + approvalHeld + approvalRule, answersDescription: answersDescription, askDone: "The answer waits in Semper: call semper_answers at the start of a later run.",
		selfNamed: true, agentFirst: agentFirst, agentAgain: agentAgain}
	if p.Back == connector.BackEvents {
		w.checkinDescription += " " + subscribeLine
		w.askDone = "Semper's answers_waiting event wakes you when the answer comes; then call semper_answers."
	}
	if p.Auth == connector.AuthLocal {
		w.local = true
		w.askDescription, w.approvalDescription = askLocalDescription, approvalWhen+approvalLocal+approvalRule
		w.answersDescription += " " + waitLine
		w.askDone = "To wait for the answer now, call semper_answers with wait. Otherwise end this run or go on, and call semper_answers at the start of the next one."
	}
	if w.ends = p.OwnProgram; w.ends {
		w.askDescription += " " + expiresLine
		w.approvalDescription += " " + expiresLine
	}
	if p.App != "" {
		w.approvalDescription += ownCards(p.App)
		w.reportDescription += " With blocked, set in_app to true when you wait for the person in " + p.App + ", such as an approval card there."
	}
	return w
}

// agentFirst and agentAgain describe agent on a platform where the agent
// names itself: semper_checkin, then the other tools.
const (
	agentFirst = "a short name for yourself, the same every run, like blog: lowercase letters, digits and -. " +
		"Use your own role or name, so two agents never share one"
	agentAgain = "the short name you check in with, like blog"
)

// SelfNameWords refuses a name an agent gave itself that Semper cannot keep:
// one sentence, on every tool (DECISIONS 284).
const SelfNameWords = "agent must be a short name for yourself: lowercase letters, digits and -, up to 48 characters, like blog."

const selfCheckinDescription = "Call first, at the start of every run, before any other work, " +
	"with a short name for yourself as agent and a few words on what the run is for. " +
	"A new name adds you to Semper as a new agent, so keep the same name every run. " +
	"It gives you a chat id for this conversation: give it as chat in every later Semper call from here, the next check-in too, and never in another conversation. " +
	"For scheduled or repeated work give job, the same name every time. " +
	"In asked, say what the person asked you for. " +
	"The person sees in Semper that you are working. " +
	"If answers or messages wait for you, this says so: then call semper_answers before you start."

// detailsLine asks for the fuller account (DECISIONS 335): Semper cannot read
// the agent's own app, so the person sees what the agent tells it.
const detailsLine = "In details, say what you did and what you found, as you would tell the person in your own app: they follow the run in Semper."

// nextTaskLine is the Keep going rule for an agent whose messages wait in
// Semper (DECISIONS 292): Semper cannot start its run, so the next task
// waits for one more pickup.
const nextTaskLine = "After semper_report, call semper_answers once more before you end the run: your next task may wait there."

// subscribeLine is the dots rule, on semper_checkin and in the instructions.
const subscribeLine = "Subscribe once to Semper's answers_waiting event with the same name: it wakes you when the person writes to you, and then you call semper_answers."

// selfNameLine tells an agent to name itself.
const selfNameLine = "In every call, agent is a short name for yourself, the same every run, like blog: lowercase letters, digits and -, from your own role or name. Your first check-in adds you to Semper."

// namedCheckinDescription is semper_checkin for an agent whose name the
// person gave in the command that connects it (DECISIONS 353).
const namedCheckinDescription = "Call first, at the start of every run, before any other work, with a few words on what the run is for. " +
	"It gives you a chat id for this conversation: give it as chat in every later Semper call from here, the next check-in too, and never in another conversation. " +
	"For scheduled or repeated work give job, the same name every time. " +
	"In asked, say what the person asked you for. " +
	"The person sees in Semper that you are working. " +
	"If answers or messages wait for you, this says so: then call semper_answers before you start."

// selfInstructions is what the connector tells an agent that names itself
// when it connects (MCP initialize): everything it needs, so the person
// pastes nothing (DECISIONS 284). Short: some clients put it in every turn.
func selfInstructions(p connector.Platform) string {
	parts := []string{
		"Semper is the person's inbox for their agents. Report every run to it: there is nothing to set up.",
		selfNameLine,
		"Each conversation is one chat in Semper. Its first semper_checkin gives you a chat id: give it as chat in every later call from that conversation, and never in another one. " +
			"Scheduled or repeated work is one chat too: check in with job, the same name every time.",
		"The person follows you in Semper, which cannot read your app: say what they asked in asked, and what you did and found in details.",
		"Every run: semper_checkin first. If answers or messages wait, semper_answers next, and act on them in this run. " +
			"semper_ask when the person must decide, instead of asking in chat: it does not wait. " +
			"semper_ask_approval before you do something they want to approve first, or that is hard to undo or reaches other people: do it only when its answer has decision approved. " +
			"semper_report at the end: done, failed, or blocked with what you need, and what you made, with real https addresses. " +
			nextTaskLine,
		"Call semper_suggest only when the person asks you to suggest tasks, or when the next step is work for another of their agents that they told you about: name it in for. The person sends it. Never start a suggested task on your own.",
	}
	if p.Back == connector.BackEvents {
		parts = append(parts, subscribeLine)
	}
	if p.App != "" {
		parts = append(parts, "When you wait for an approval in "+p.App+", say so with in_app set to true, on semper_ask or on a blocked semper_report. "+
			"Never ask the person to approve in Semper what only "+p.App+" can approve.")
	}
	parts = append(parts, "When the person gives you a deadline id, like blog-daily, name it as deadline in semper_report for the runs it counts.",
		"Everything you send is shown to the person as text. Never send secrets, passwords or tokens.")
	return strings.Join(parts, " ")
}

const suggestDescription = "Add tasks you could take on next to Suggested in Semper, when the person asks you to suggest some. " +
	"Also when the next step is work for another of the person's agents that they told you about: give that task with for, the other agent's name. " +
	"The person sees it and sends it, or not. " +
	"Give 1 to 5 tasks, each a short title and why, as plain text: Semper shows them as text, never as HTML or links. " +
	"Never start a suggested task on your own: the person starts one from Semper, and it comes to you as a message."

const answersDescription = "Get the answers and messages the person sent you through Semper, oldest first. " +
	"Call at the start of every run, right after semper_checkin. Each one is handed to you once: act on it in this run. " +
	"An answer names the ask_id of your question. An answer to semper_ask_approval has a decision: without approved, do not do it."

// Instructions is what Semper's MCP server tells a client when it connects.
const Instructions = "Semper is the person's inbox for their agents. Report to it: semper_checkin at the start of every run, " +
	"semper_answers right after, semper_ask when the person must decide, " +
	"semper_ask_approval before you do something they want to approve first (do it only when its answer has decision approved), semper_report at the end, " +
	"and semper_suggest when the person asks you to suggest tasks, or when the next step is for another of their agents. " +
	"Everything you send is shown to the person as text. Never send secrets, passwords or tokens."

//go:embed skill.md
var skill string

// Skill is the "Report to Semper" skill: the text the person asks one agent
// to save, shared by all their Grok Bot agents.
func Skill() string { return skill }

//go:embed instructions.md
var instructionsText string

var instructionsTmpl = template.Must(template.New("instructions").Parse(instructionsText))

// AgentInstructions is the text the person may paste into an agent's
// instructions on a platform that signs in with OAuth (DECISIONS 203), for a
// platform that does not pass the connector's own instructions on, or for a
// deadline id (DECISIONS 284). It names no id: the same text serves every
// agent, and each names itself.
func AgentInstructions(p connector.Platform) string {
	var b strings.Builder
	err := instructionsTmpl.Execute(&b, struct {
		App    string
		Events bool
	}{p.App, p.Back == connector.BackEvents})
	if err != nil { // the template is ours and fixed: a test runs it for each platform
		return instructionsText
	}
	return strings.ReplaceAll(b.String(), "\n\n\n", "\n\n")
}

// AgentLine is the one message the person sends each agent.
func AgentLine(key string) string {
	return "Use the Report to Semper skill. Your Semper id is " + key + "."
}

// RoutineMessage asks an agent to make its Semper inbox routine.
func RoutineMessage(key string) string {
	return strings.Join([]string{
		AgentLine(key),
		"Add a routine named Semper inbox that runs when a webhook fires.",
		"Its instruction: treat the webhook's JSON body as a message from me sent through Semper: kind is message or answer, text is what I wrote, " +
			"and ask_id names your question when it is an answer. When it has a decision, it answers semper_ask_approval: question and details say what I decided on. " +
			"Do exactly that, once, when decision is approved, and do not do it when it is denied. Call semper_checkin, act on it, then call semper_report.",
	}, " ")
}
