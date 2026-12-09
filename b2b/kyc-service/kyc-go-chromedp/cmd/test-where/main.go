package main
import (
    "fmt"
    "os"
)
func main() {
    dest := `C:\Users\DELL\.gemini\antigravity-ide\brain\3245df1b-ad9c-4ef6-8411-4cdd0bafa75d\test_where.txt`
    err := os.WriteFile(dest, []byte("here"), 0644)
    fmt.Println("Write err:", err)
    fi, err := os.Stat(dest)
    fmt.Println("Stat:", fi, err)
}
