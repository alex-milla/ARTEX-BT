package agent

// reportPublishingRule is appended to the code-owned file-output tails of every
// agent (chat, main, planner, worker). It deliberately lives outside the
// DB-editable prompt bodies: an operator edit to a prompt must not be able to
// remove the rule that tells the model where deliverables belong.
//
// The rule backs the host tools registered in server/report_tools.go. Keeping
// the tool and its instruction together is what makes a report requested in a
// chat session (for example conv-31) land in the GUI instead of being left as
// an orphan .md file in the session's working directory.
const reportPublishingRule = `

**Report deliverables**: when the user asks for a report, executive summary, technical assessment, remediation plan, or any Markdown document as the RESULT of the work, publish it with the publish_report tool (set kind to executive / technical / remediation / general and pass the complete document as content). publish_report is the delivery path: the operator reads, copies and downloads the document from the GUI's Reports page. Writing a .md file into the working directory alone does NOT deliver a report — scratch files may still live there, but the final document must also be published. Call list_reports before publishing a follow-up so an existing deliverable is updated instead of duplicated (pass its report_id).`
