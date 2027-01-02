package htmltext

import "testing"

func TestMarkdown(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"paragraphs and breaks", `<div><p>Job Description</p><p>Line&nbsp;one<br/>Line &amp; two</p></div>`, "Job Description\n\nLine one\nLine & two"},
		{"hidden content and images", `<!-- c --><style>.x{}</style><SCRIPT>alert(1)</SCRIPT><div>A<img src="data:image/png;base64,TESTDATA"></div>`, "A"},
		{"headings and lists", "<H2 style=\"x\">About\n the role</H2><ul>\n\t<li><span>One</span></li>\n\t<li><p>Two</p></li>\n</ul><p>After</p>", "## About the role\n\n- One\n- Two\n\nAfter"},
		{"nested list", `<ul><li>A<ul><li>B</li></ul></li><li>C</li></ul>`, "- A\n  - B\n- C"},
		{"double break is a paragraph", `<span>ID: 1 <br><br>Join us</span>`, "ID: 1\n\nJoin us"},
		{"inline emphasis keeps phrases whole", `<p><b>Senior</b> <i>Analyst</i></p>`, "Senior Analyst"},
		{"no text", `<div> <p>&nbsp;</p><script>x</script></div>`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ""
			if p := Markdown(tc.in); p != nil {
				got = *p
			}
			if got != tc.want {
				t.Fatalf("Markdown = %q, want %q", got, tc.want)
			}
		})
	}
}
