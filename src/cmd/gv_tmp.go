package main
import ("fmt";"os";"Nsoar/lexer";"Nsoar/parser")
func main(){
  for _,f:=range os.Args[1:]{
    b,_:=os.ReadFile(f)
    toks:=lexer.Tokenize(string(b),f)
    _,d:=parser.Parse(toks,f)
    fmt.Printf("### %s\n",f)
    if d!=nil{ for _,x:=range d.All(){ fmt.Printf("  %d:%d %s\n",x.Pos.Line,x.Pos.Column,x.Message) } }
  }
}
