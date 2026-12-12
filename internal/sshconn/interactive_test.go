package sshconn

import "testing"

// A bastion's second-factor menu arrives as one prompt whose last line is
// where the answer goes. The dialog must still carry every line of it.
func TestInteractiveQuestionsKeepAMenuAboveItsPromptLine(t *testing.T) {
	questions := interactiveQuestions("", "", []string{"1. OTP\r\n2. EMAIL\nOption> "}, []bool{true})
	if len(questions) != 1 {
		t.Fatalf("questions = %#v", questions)
	}
	got := questions[0]
	if got.Text != "Option> " || got.Context != "1. OTP\n2. EMAIL" || got.Secret {
		t.Fatalf("question = %#v", got)
	}
}

// The round's name and instruction come before its first question only, and a
// server cannot put terminal control sequences into the dialog.
func TestInteractiveQuestionsPutTheInstructionBeforeTheFirstQuestion(t *testing.T) {
	questions := interactiveQuestions("Login", "Two-factor\x1b[31m authentication\n", []string{"Password: ", "Code:\n\x07Verification code: "}, []bool{false, true})
	if len(questions) != 2 {
		t.Fatalf("questions = %#v", questions)
	}
	if questions[0].Text != "Password: " || questions[0].Context != "Login\nTwo-factor[31m authentication" || !questions[0].Secret {
		t.Fatalf("first = %#v", questions[0])
	}
	if questions[1].Text != "Verification code: " || questions[1].Context != "Code:" || questions[1].Secret {
		t.Fatalf("second = %#v", questions[1])
	}
}
