#![forbid(unsafe_code)]

#[tokio::main]
async fn main() {
    if let Err(error) = ai_gateway::run().await {
        tracing::error!(
            target: "gateway",
            error = %error,
            "gateway stopped"
        );
        std::process::exit(1);
    }
}
