package app

import "github.com/imranbru99/praisonai-alternative-source-code/internal/platform"

// Brand is the product description used on every page.
var Brand = platform.Brand{
	Name: "Callsheet", Tagline: "The whole team on one page",
	Description: "Callsheet keeps a team of agents in one readable YAML file: who does what, with which tools, in which order, for how much money. The file is checked, compared, approved, tested and run, on your own server or from the command line.",
	Repo:        "https://github.com/imranbru99/praisonai-alternative-source-code",
	Features: []platform.Feature{
		{Icon: "file", Title: "One file, read by people", Text: "Agents, tasks, order, conditions, limits and tests stand in one YAML file. Each mistake is named with line, column and a proposal."},
		{Icon: "list", Title: "A plan before anything happens", Text: "See the order, the texts that would be sent and the most a run can cost. Nothing is sent for it."},
		{Icon: "share", Title: "Changes in plain words", Text: "“The agent writer gets the tool fetch.” “One run may cost up to $0.90 instead of $0.40.” Next to it, the changed lines."},
		{Icon: "shield", Title: "More rights need a second person", Text: "A version that may open, reach or spend more waits until a manager other than its author approves it. One that may not do more counts at once."},
		{Icon: "play", Title: "Runs beside the text", Text: "Follow a run next to the file. Every request, tool and check knows the line it comes from."},
		{Icon: "check", Title: "Results are checked", Text: "Form, length, words that must or must not be there, comparisons, and numbers that have to occur in the source. If something is wrong, the agent gets up to two more tries."},
		{Icon: "card", Title: "A ceiling that holds", Text: "Before each request the highest possible price is set aside. If it could pass the limit of the run or the month, the request is not sent."},
		{Icon: "clock", Title: "Go on, without paying twice", Text: "After a failure, finished tasks and answered requests are kept. If a request was out when the server stopped, a person decides about it."},
		{Icon: "code", Title: "Tests without a model", Text: "Write papers and answers into the file, and what has to come out. The tests run in milliseconds and cost nothing."},
		{Icon: "gear", Title: "Narrow tools", Text: "Read a named text or table, filter, total, calculate exactly, fetch from a named host. There is no tool for commands or code."},
		{Icon: "globe", Title: "Four ways to begin", Text: "By hand, on a schedule that survives moved clocks, by a signed webhook, or through a public form with limits for each day and visitor."},
		{Icon: "folder", Title: "Works without the server", Text: "check, format, plan, run, test and diff are commands of the same program. push and pull connect your repository with the server."},
	},
	FAQ: []platform.QA{
		{Q: "Do I need a language model?", A: "Not for checking, formatting, planning, comparing and testing, and not for sheets whose tasks use tools and texts only. To let an agent answer, connect any service with an OpenAI-compatible address, or one on your own machine."},
		{Q: "Is this all of YAML?", A: "No, a small and strict part of it. Names twice in a group, anchors, tags, tabs, several documents and very deep files are refused with a reason. What is accepted means the same to other YAML programs once it is formatted."},
		{Q: "Can a text or a page change what an agent may do?", A: "No. What a model, a page, a paper or a person writes is put in as marked material and never read as part of the file. Tools, papers, hosts and limits come from the approved version alone. A model can still be talked into a bad answer, so check results that matter."},
		{Q: "How exact is the highest cost?", A: "It counts one token for every byte sent and the longest answer the agent may give, at the price you entered. Real runs cost much less. It is only right if the prices are right and the service keeps to the longest answer."},
		{Q: "What happens when the server stops during a run?", A: "The run goes on after the start. A request that was out is never repeated on its own, because it may have been paid. The run waits and asks you."},
		{Q: "Who can see a sheet and its runs?", A: "Everybody in the workspace, including viewers. That covers inputs, papers and answers. Use a second workspace for what a team must not see."},
		{Q: "Can I take over my agents.yaml?", A: "Files with roles or agents and their tasks are read. You get a sheet and a list, line by line, of everything that was changed or left out. Tools of other programs are always left out."},
		{Q: "Is it connected to PraisonAI?", A: "No. Callsheet is independent software. It shares the idea of a team in a YAML file with PraisonAI, and is not made or endorsed by its authors."},
	},
	Plans: []platform.Plan{
		{Key: "free", Name: "Short", Blurb: "For the first useful sheet.", Limits: map[string]int64{"sheets": 5, "runs": 100, "seats": 3}, Perks: []string{"5 sheets", "100 runs a month", "Unlimited versions and tests", "3 members"}},
		{Key: "team", Name: "Feature", Blurb: "For a team that relies on it.", Price: 2600, Limits: map[string]int64{"sheets": 60, "runs": 5000, "seats": 20}, Perks: []string{"60 sheets", "5,000 runs a month", "Unlimited versions and tests", "20 members"}},
		{Key: "large", Name: "Series", Blurb: "For organisations.", Price: 9400, Limits: map[string]int64{"sheets": -1, "runs": -1, "seats": -1}, Perks: []string{"Unlimited sheets", "Unlimited runs", "Unlimited versions and tests", "Unlimited members"}},
	},
	Nav: []platform.NavItem{
		{Href: "/app/sheets", Label: "Sheets", Icon: "file", Min: "viewer"}, {Href: "/app/takes", Label: "Runs", Icon: "play", Min: "viewer"}, {Href: "/app/papers", Label: "Papers", Icon: "folder", Min: "viewer"}, {Href: "/app/connections", Label: "Models", Icon: "plug", Min: "viewer"}, {Href: "/app/costs", Label: "Costs", Icon: "chart", Min: "viewer"},
	},
	Metrics: map[string]string{"runs": "runs"},
	About: []string{
		"A film crew of sixty people gets one page every evening. It says who has to be where, when, with what, and whom to call. When something changes, a new page comes out on paper of another colour, and nobody works from the old one.",
		"Callsheet does the same for a team of agents. The page is a file. It can be read by somebody who does not write programs, it says what everybody may do and spend, and a new version is easy to tell from the old one.",
	},
	DocsIntro: "Everything about the file, the command line and the API.",
	Post: platform.Post{
		Title:   "Read the limits first",
		Summary: "How to review a file that describes a team of agents, in five minutes and in the right order.",
		Body: `Somebody sends you a new version of a file. It describes four agents and nine tasks, and they ask you to approve it. Most people begin to read at the top. That is a mistake, because the top is about names and good intentions.

Begin with the limits. How much can one run cost, how many requests can it send, how long can it take? Multiply the cost by the number of runs in a month. If the result would make you call somebody, stop reading and call them.

Then read the tools. For each agent, ask what it can open and what it can reach. The dangerous part is rarely one tool. It is two together: an agent that opens the price list and may also fetch from a host outside. What stands in the list can then travel inside an address. A good comparison says so, but you should learn to see it as well.

Third, follow the text of strangers. If there is a public form or a fetched page, mark every task that reads it. Then ask what the worst sentence in it could cause. If the answer is a bad paragraph that a person will read, fine. If the answer is a wrong number in an invoice, there has to be a check behind it that does not ask a model.

Only now read the assignments. They matter for quality, and quality is what tests are for. Look at the tests instead of judging the wording: is there one for an empty list, one for a long list, one for an answer that ignores what was asked? If the only test is the good case, ask for a second one. It takes the author ten minutes and saves you the discussion about adjectives.

At last, look at what is no longer there. A removed check does not stand out. In a comparison it is one red line between forty green ones. Read the red lines twice.

Five minutes are enough for this, and the order is the point. A file with weak wording and tight limits does little harm. A file with beautiful wording and no limits is the one you will remember.`,
	},
}
