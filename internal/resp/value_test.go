package resp

import "testing"

func TestAppendTo(t *testing.T) {
	tests := []struct {
		name  string
		value Value
		want  string
	}{
		{"simple string", SimpleString("OK"), "+OK\r\n"},
		{"error", Error("ERR syntax error"), "-ERR syntax error\r\n"},
		{"error with line breaks", Error("ERR unknown command 'a\r\n+OK'"), "-ERR unknown command 'a  +OK'\r\n"},
		{"integer", Integer(-42), ":-42\r\n"},
		{"bulk string", BulkString("a\r\nb"), "$4\r\na\r\nb\r\n"},
		{"empty bulk string", BulkString(""), "$0\r\n\r\n"},
		{"null", Null{}, "$-1\r\n"},
		{"empty array", Array{}, "*0\r\n"},
		{"nested array", Array{Integer(1), Array{Null{}, BulkString("k")}}, "*2\r\n:1\r\n*2\r\n$-1\r\n$1\r\nk\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(tt.value.AppendTo([]byte("before"))); got != "before"+tt.want {
				t.Errorf("AppendTo() = %q, want %q", got, "before"+tt.want)
			}
		})
	}
}
